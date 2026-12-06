# Copyright 2026 NVIDIA CORPORATION
# SPDX-License-Identifier: Apache-2.0

"""Run prebuilt, identical-workload Linux binaries in alternating order."""

import argparse
import hashlib
import json
import os
import platform
import re
import statistics
import subprocess
from pathlib import Path


BENCHMARK = 'BenchmarkReclaimManySingleGPUJobsFullCycleWithMinRuntime_500Node'


def sha256(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def gc_summary(log):
    cycles = []
    pattern = re.compile(
        r'^gc (\d+) @([\d.]+)s .*?: ([\d.+]+) ms clock, '
        r'([\d.+/]+) ms cpu, (\d+)->(\d+)->(\d+) MB, (\d+) MB goal'
    )
    for line in log.splitlines():
        match = pattern.search(line)
        if not match:
            continue
        clocks = [float(value) for value in match[3].split('+')]
        cpu = match[4].split('+')
        mark = [float(value) for value in cpu[1].split('/')]
        cycles.append({
            'cycle': int(match[1]), 'at_seconds': float(match[2]),
            'clock_ms': clocks, 'cpu_raw_ms': match[4],
            'mark_assist_cpu_ms': mark[0],
            'mark_background_cpu_ms': mark[1], 'mark_idle_cpu_ms': mark[2],
            'heap_before_mb': int(match[5]), 'heap_after_mb': int(match[6]),
            'heap_live_mb': int(match[7]), 'heap_goal_mb': int(match[8]),
            'forced': '(forced)' in line,
        })
    return {
        'cycles': cycles, 'count': len(cycles),
        'scope': 'Whole process, including benchmark startup and final heap-profile collections',
        'forced_count': sum(c['forced'] for c in cycles),
        'stw_clock_ms': sum(c['clock_ms'][0] + c['clock_ms'][-1] for c in cycles),
        'mark_assist_cpu_ms': sum(c['mark_assist_cpu_ms'] for c in cycles),
        'mark_background_cpu_ms': sum(c['mark_background_cpu_ms'] for c in cycles),
        'mark_idle_cpu_ms': sum(c['mark_idle_cpu_ms'] for c in cycles),
        'peak_heap_after_mb': max((c['heap_after_mb'] for c in cycles), default=0),
        'peak_heap_live_mb': max((c['heap_live_mb'] for c in cycles), default=0),
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--artifacts', type=Path, required=True)
    parser.add_argument('--output', type=Path, required=True)
    parser.add_argument('--binary', action='append', required=True, help='label=filename under artifacts')
    parser.add_argument('--rounds', type=int, default=6)
    parser.add_argument('--profiles-only', action='store_true')
    parser.add_argument('--native', action='store_true', help='run directly on a Linux host')
    parser.add_argument('--image', default='builder:1.26.10-bookworm')
    parser.add_argument('--cpuset', default='8-11')
    parser.add_argument('--memory', default='6g')
    args = parser.parse_args()
    if args.rounds < 2 and not args.profiles_only:
        parser.error('at least two rounds required')
    binaries = dict(value.split('=', 1) for value in args.binary)
    if len(binaries) != len(args.binary) or len(binaries) < 2:
        parser.error('at least two unique binary labels required')
    for label, name in binaries.items():
        if not re.fullmatch(r'[a-zA-Z0-9_-]+', label) or Path(name).name != name:
            parser.error('labels and binary filenames must not contain paths')
        if not (args.artifacts / name).is_file():
            parser.error(f'missing binary {name}')
    docker = [
        'docker', 'run', '--rm', '--cpuset-cpus=' + args.cpuset,
        '--memory=' + args.memory, '-u', '502:20', '-e', 'GOMAXPROCS=4',
        '-v', str(args.artifacts.resolve()) + ':/out', '-w', '/out',
    ]
    if args.native:
        if platform.system() != 'Linux':
            parser.error('--native requires Linux')
        metadata = platform.platform() + '\n' + subprocess.check_output(['go', 'version'], text=True)
        metadata += 'affinity=' + str(sorted(os.sched_getaffinity(0))) + '\n'
        for name in ['GOGC', 'GOMEMLIMIT', 'GODEBUG']:
            metadata += f'{name}={os.environ.get(name, "unset")}\n'
        image = 'native ' + platform.machine()
    else:
        metadata = subprocess.check_output(docker + [args.image, 'sh', '-c',
            'uname -a; go version; cat /sys/fs/cgroup/cpuset.cpus.effective; '
            'cat /sys/fs/cgroup/memory.max; printenv GOGC GOMEMLIMIT GODEBUG || true'], text=True)
        image = subprocess.check_output(['docker', 'image', 'inspect', args.image,
            '--format', '{{.Id}} {{.Architecture}}'], text=True).strip()
    artifact = {
        'copyright': 'Copyright 2026 NVIDIA CORPORATION', 'license': 'Apache-2.0',
        'benchmark': BENCHMARK, 'environment': metadata,
        'image': image,
        'cpu_set': sorted(os.sched_getaffinity(0)) if args.native else args.cpuset,
        'memory_limit': (Path('/sys/fs/cgroup/memory.max').read_text().strip()
                         if args.native and Path('/sys/fs/cgroup/memory.max').exists()
                         else 'host default' if args.native else args.memory),
        'gomaxprocs': 4,
        'iterations': 1, 'profiles_only': args.profiles_only,
        'binary_hashes': {label: sha256(args.artifacts / name) for label, name in binaries.items()},
        'runner_sha256': sha256(Path(__file__)),
        'samples': [], 'complete': False,
        'limits': ('Native Linux ' + platform.machine() + '. ' if args.native else
                  'Native Docker Linux ARM64 on Apple host; not native CI Linux AMD64. ') +
                  'No scheduler budget overrides or workload changes. Profiling samples '
                  'are separate from timing samples. Unset GOGC/GOMEMLIMIT use runtime defaults.',
    }
    rounds = 1 if args.profiles_only else args.rounds
    for round_index in range(rounds):
        order = list(binaries)
        if round_index % 2:
            order.reverse()
        for label in order:
            stem = f'{args.output.stem}-round-{round_index + 1}-{label}'
            log_path = args.artifacts / (stem + '.log')
            trace_path = args.artifacts / (stem + '-stderr.log')
            env = ['-e', 'GODEBUG=gctrace=1'] if args.profiles_only else []
            command = docker + env + [args.image, '/out/' + binaries[label],
                '-test.run=^$', '-test.bench=^' + BENCHMARK + '$',
                '-test.benchtime=1x', '-test.benchmem=true', '-test.count=1', '-test.timeout=15m']
            if args.native:
                command = [str((args.artifacts / binaries[label]).resolve())] + command[len(docker) + len(env) + 2:]
            if args.profiles_only:
                output_dir = str(args.artifacts.resolve()) + '/' if args.native else '/out/'
                command += ['-test.cpuprofile=' + output_dir + stem + '.cpu',
                            '-test.memprofile=' + output_dir + stem + '.mem']
            run_env = None
            if args.native:
                run_env = dict(os.environ, GOMAXPROCS='4')
                if args.profiles_only:
                    run_env['GODEBUG'] = 'gctrace=1'
                else:
                    run_env.pop('GODEBUG', None)
            # GC and benchmark writes can interleave at byte boundaries in a shared file.
            with log_path.open('w') as log, trace_path.open('w') as trace:
                subprocess.run(command, stdout=log, stderr=trace, env=run_env, check=True, timeout=900)
            content = log_path.read_text()
            rows = [line for line in content.splitlines() if line.startswith(BENCHMARK + '-')]
            if len(rows) != 1 or '\nPASS\n' not in content:
                raise RuntimeError(f'incomplete benchmark in {log_path}')
            tokens = rows[0].split()
            metrics = {tokens[i + 1]: float(tokens[i]) for i in range(2, len(tokens) - 1, 2)}
            if int(tokens[1]) != 1 or metrics.get('full_cycles/op') != 1:
                raise RuntimeError(f'unexpected workload iteration count in {log_path}')
            sample = {
                'label': label, 'round': round_index + 1, 'command': command,
                'Nanoseconds': int(metrics['ns/op']), 'AllocatedBytes': int(metrics['B/op']),
                'Allocations': int(metrics['allocs/op']), 'metrics': metrics,
                'log': str(log_path), 'log_sha256': sha256(log_path),
                'stderr_log': str(trace_path), 'stderr_log_sha256': sha256(trace_path),
                'effective_environment': {'GOMAXPROCS': '4',
                                          'GODEBUG': 'gctrace=1' if args.profiles_only else 'unset'},
            }
            if args.profiles_only:
                sample['gc'] = gc_summary(trace_path.read_text())
                sample['profile_hashes'] = {ext: sha256(args.artifacts / (stem + '.' + ext))
                                            for ext in ['cpu', 'mem']}
            artifact['samples'].append(sample)
            args.output.write_text(json.dumps(artifact, indent=2) + '\n')
            print(f'{round_index + 1}/{rounds} {label}: {sample["Nanoseconds"] / 1e9:.3f}s, '
                  f'{sample["AllocatedBytes"]} B/op', flush=True)
    artifact['medians'] = {
        label: {key: statistics.median(s[key] for s in artifact['samples'] if s['label'] == label)
                for key in ['Nanoseconds', 'AllocatedBytes', 'Allocations']}
        for label in binaries
    }
    artifact['complete'] = True
    args.output.write_text(json.dumps(artifact, indent=2) + '\n')


if __name__ == '__main__':
    main()
