# Copyright 2026 NVIDIA CORPORATION
# SPDX-License-Identifier: Apache-2.0

"""Run the complete reclaim benchmark history in independent Linux process blocks.

Optional profiling instruments the entire block; never mix those samples with an
unprofiled timing cohort. All six counts within a block share process history.
"""

import argparse
import json
import os
import platform
import re
import statistics
import subprocess
from collections import Counter
from pathlib import Path

from run_linux_min_runtime_benchmarks import BENCHMARK, gc_summary, sha256


def parse_rows(content):
    rows = []
    pending = None
    for line in content.splitlines():
        # GC output can follow the printed benchmark name before its result.
        # Keep that name until the numeric result arrives on a later line.
        named = re.match(r'^(Benchmark\S+)-(\d+)(?:\s+|$)(.*)$', line)
        if named:
            if pending is not None:
                raise ValueError('benchmark name without a completed result: ' + pending[0])
            pending = (named[1], int(named[2]))
            line = named[3]
        result = re.match(r'^\s*(\d+)\s+(.+\bns/op\b.*)$', line)
        if not result:
            if 'ns/op' in line:
                raise ValueError('malformed benchmark result: ' + line)
            continue
        if pending is None:
            raise ValueError('numeric benchmark result without a benchmark name: ' + line)
        name, procs = pending
        tokens = result[2].split()
        if len(tokens) % 2:
            raise ValueError('incomplete benchmark metrics: ' + line)
        units = tokens[1::2]
        if len(set(units)) != len(units):
            raise ValueError('duplicate benchmark metric: ' + line)
        metrics = {tokens[i + 1]: float(tokens[i]) for i in range(0, len(tokens), 2)}
        if not {'ns/op', 'B/op', 'allocs/op'}.issubset(metrics):
            raise ValueError('missing benchmark metrics: ' + line)
        rows.append({
            'Benchmark': name, 'GOMAXPROCS': procs,
            'Iterations': int(result[1]), 'Ordinal': len(rows) + 1,
            'BenchmarkCountOrdinal': 1 + sum(r['Benchmark'] == name for r in rows),
            'Nanoseconds': int(metrics['ns/op']),
            'AllocatedBytes': int(metrics['B/op']),
            'Allocations': int(metrics['allocs/op']), 'metrics': metrics,
        })
        pending = None
    if pending is not None:
        raise ValueError('benchmark name without a completed result: ' + pending[0])
    names = [f'BenchmarkReclaimLargeJobs_{size}Node' for size in [10, 50, 100, 200, 500, 1000]]
    names.extend(f'BenchmarkReclaimManySingleGPUJobsFullCycle_{size}Node' for size in [10, 50, 100, 200, 500])
    names.append(BENCHMARK)
    counts = Counter(row['Benchmark'] for row in rows)
    if counts != Counter({name: 6 for name in names}):
        raise ValueError('expected six measurements of all twelve original benchmarks: ' + str(counts))
    if [row['Benchmark'] for row in rows] != [name for name in names for _ in range(6)]:
        raise ValueError('unexpected benchmark process history order')
    if any(row['GOMAXPROCS'] != 4 or row['Iterations'] < 1 for row in rows):
        raise ValueError('unexpected GOMAXPROCS or iteration count')
    if '\nPASS\n' not in content or re.search(r'(?m)^(?:FAIL|--- FAIL:)', content):
        raise ValueError('benchmark process did not report an unambiguous PASS')
    return rows


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--native', action='store_true')
    parser.add_argument('--artifacts', type=Path, required=True)
    parser.add_argument('--output', type=Path, required=True)
    parser.add_argument('--binary', action='append', required=True, help='label=filename under artifacts')
    parser.add_argument('--rounds', type=int, choices=[1, 2], default=1,
                        help='one AB pair or two ABBA process-block pairs')
    parser.add_argument('--profiles', action='store_true',
                        help='instrument entire history with CPU/memory profiles and GC tracing')
    parser.add_argument('--image', default='builder:1.26.10-bookworm')
    parser.add_argument('--cpuset', default='8-11')
    parser.add_argument('--memory', default='6g')
    parser.add_argument('--timeout', type=int, default=7200, help='seconds allowed per complete process block')
    args = parser.parse_args()
    binaries = dict(value.split('=', 1) for value in args.binary)
    if len(binaries) != len(args.binary) or len(binaries) < 2:
        parser.error('at least two unique binary labels required')
    for label, name in binaries.items():
        if not re.fullmatch(r'[a-zA-Z0-9_-]+', label) or Path(name).name != name:
            parser.error('labels and binary filenames must not contain paths')
        if not (args.artifacts / name).is_file():
            parser.error('missing binary ' + name)
    if args.timeout < 1:
        parser.error('--timeout must be positive')
    if args.native and platform.system() != 'Linux':
        parser.error('--native requires Linux')
    docker = ['docker', 'run', '--rm', '--cpuset-cpus=' + args.cpuset,
              '--memory=' + args.memory, '-u', '502:20', '-e', 'GOMAXPROCS=4',
              '-v', str(args.artifacts.resolve()) + ':/out', '-w', '/out']
    if args.native:
        metadata = platform.platform() + '\n' + subprocess.check_output(['go', 'version'], text=True)
        metadata += 'affinity=' + str(sorted(os.sched_getaffinity(0))) + '\n'
        metadata += ''.join(f'{name}={os.environ.get(name, "unset")}\n' for name in ['GOGC', 'GOMEMLIMIT', 'GODEBUG'])
        image = 'native ' + platform.machine()
    else:
        metadata = subprocess.check_output(docker + [args.image, 'sh', '-c',
            'uname -a; go version; cat /sys/fs/cgroup/cpuset.cpus.effective; '
            'cat /sys/fs/cgroup/memory.max; printenv GOGC GOMEMLIMIT GODEBUG || true'], text=True)
        image = subprocess.check_output(['docker', 'image', 'inspect', args.image,
                                        '--format', '{{.Id}} {{.Architecture}}'], text=True).strip()
    artifact = {
        'copyright': 'Copyright 2026 NVIDIA CORPORATION', 'license': 'Apache-2.0',
        'environment': metadata, 'image': image, 'gomaxprocs': 4,
        'cpu_set': sorted(os.sched_getaffinity(0)) if args.native else args.cpuset,
        'memory_limit': (Path('/sys/fs/cgroup/memory.max').read_text().strip()
                         if args.native and Path('/sys/fs/cgroup/memory.max').exists()
                         else 'host default' if args.native else args.memory),
        'benchmark_selection': '.', 'count': 6, 'benchtime': 'Go default (no override)',
        'instrumented': args.profiles,
        'effective_godebug': 'gctrace=1' if args.profiles else 'unset',
        'binary_hashes': {label: sha256(args.artifacts / name) for label, name in binaries.items()},
        'blocks': [], 'complete': False,
        'limitations': [
            'Six measurements of a benchmark in one block share process history and are correlated; they are not six independent process runs.',
            'All package benchmarks run in registered order with default duration. Iteration counts may differ by implementation.',
            'Profiled blocks instrument the complete history and are diagnostic evidence, separate from unprofiled timing cohorts.',
            'GC summaries cover the entire process, including benchmark framework and memory-profile forced collections.',
            'Post-run heap/goroutine snapshots, if supplied by an identical TestMain overlay, occur after all benchmarks and do not isolate the final benchmark entry boundary.',
        ],
    }
    args.output.write_text(json.dumps(artifact, indent=2) + '\n')
    for round_index in range(args.rounds):
        order = list(binaries)
        if round_index % 2:
            order.reverse()
        for label in order:
            stem = f'{args.output.stem}-round-{round_index + 1}-{label}'
            log_path = args.artifacts / (stem + '.log')
            trace_path = args.artifacts / (stem + '-stderr.log')
            output_dir = str(args.artifacts.resolve()) + '/' if args.native else '/out/'
            post_prefix = output_dir + stem + '-postrun'
            flags = ['-test.run=^$', '-test.bench=.', '-test.benchmem=true',
                     '-test.count=6', f'-test.timeout={args.timeout}s']
            if args.profiles:
                flags += ['-test.cpuprofile=' + output_dir + stem + '.cpu',
                          '-test.memprofile=' + output_dir + stem + '.mem']
            run_env = None
            if args.native:
                command = [str((args.artifacts / binaries[label]).resolve())] + flags
                run_env = dict(os.environ, GOMAXPROCS='4', KAI_HISTORY_POSTRUN_PREFIX=post_prefix)
                run_env.pop('GODEBUG', None)
                if args.profiles:
                    run_env['GODEBUG'] = 'gctrace=1'
            else:
                env_flags = ['-e', 'KAI_HISTORY_POSTRUN_PREFIX=' + post_prefix,
                             '-e', 'GODEBUG=' + ('gctrace=1' if args.profiles else '')]
                command = docker + env_flags + [args.image, '/out/' + binaries[label]] + flags
            block = {'label': label, 'round': round_index + 1,
                     'process_block_ordinal': len(artifact['blocks']) + 1,
                     'command': command, 'log': str(log_path), 'stderr_log': str(trace_path),
                     'complete': False}
            artifact['blocks'].append(block)
            try:
                # Separate file descriptors prevent GC writes from corrupting benchmark rows.
                with log_path.open('w') as log, trace_path.open('w') as trace:
                    subprocess.run(command, stdout=log, stderr=trace,
                                   env=run_env, check=True, timeout=args.timeout + 60)
                content = log_path.read_text()
                block['samples'] = parse_rows(content)
                target = [row for row in block['samples'] if row['Benchmark'] == BENCHMARK]
                block['target_sample_ordinals'] = [row['Ordinal'] for row in target]
                block['target_medians'] = {key: statistics.median(row[key] for row in target)
                                           for key in ['Nanoseconds', 'AllocatedBytes', 'Allocations']}
                if args.profiles:
                    block['gc'] = gc_summary(trace_path.read_text())
                block['complete'] = True
            except Exception as error:
                block['error'] = str(error)
                raise
            finally:
                if log_path.exists():
                    block['log_sha256'] = sha256(log_path)
                if trace_path.exists():
                    block['stderr_log_sha256'] = sha256(trace_path)
                block['diagnostic_files'] = {}
                for suffix in ['.cpu', '.mem', '-postrun.json', '-postrun.goroutines.txt']:
                    path = args.artifacts / (stem + suffix)
                    if path.exists():
                        block['diagnostic_files'][str(path)] = sha256(path)
                args.output.write_text(json.dumps(artifact, indent=2) + '\n')
            print(f'{round_index + 1}/{args.rounds} {label}: {len(block["samples"])} rows; '
                  f'target median {block["target_medians"]["Nanoseconds"] / 1e9:.3f}s', flush=True)
    artifact['complete'] = True
    args.output.write_text(json.dumps(artifact, indent=2) + '\n')


if __name__ == '__main__':
    main()
