# Copyright 2026 NVIDIA CORPORATION
# SPDX-License-Identifier: Apache-2.0

"""Compare original reclaim benchmarks on two already prepared worktrees."""

import argparse
import hashlib
import json
import platform
import re
import statistics
import subprocess
from pathlib import Path


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--baseline', required=True, type=Path)
    parser.add_argument('--candidate', required=True, type=Path)
    parser.add_argument('--output', required=True, type=Path)
    parser.add_argument('--logs', required=True, type=Path)
    parser.add_argument('--rounds', type=int, default=7)
    parser.add_argument('--benchtime', default='3x')
    args = parser.parse_args()
    if args.rounds < 2:
        parser.error('at least two rounds are required')
    args.logs.mkdir(parents=True, exist_ok=True)
    pattern = (
        '^(BenchmarkReclaimUnschedulableDistributedJob_(10|100)Node|'
        'BenchmarkReclaimLargeJobs_(10|100)Node|'
        'BenchmarkReclaimManySingleGPUJobsFullCycle_(10|100)Node)$'
    )
    command = [
        'go', 'test', '-p', '1', './pkg/scheduler/actions/reclaim',
        './pkg/scheduler/actions/integration_tests/reclaim', '-run', '^$',
        '-bench', pattern, '-benchtime=' + args.benchtime, '-benchmem', '-count=1',
    ]
    series, logs = {}, []
    for iteration in range(args.rounds):
        order = ['baseline', 'candidate']
        if iteration % 2:
            order.reverse()
        for side in order:
            log = args.logs / f'round-{iteration + 1}-{side}.log'
            with log.open('w') as output:
                subprocess.run(
                    command, cwd=getattr(args, side), stdout=output,
                    stderr=subprocess.STDOUT, check=True,
                )
            found = 0
            for line in log.read_text().splitlines():
                if not line.startswith('Benchmark'):
                    continue
                tokens = line.split()
                name = re.sub(r'-\d+$', '', tokens[0])
                metrics = {
                    tokens[index + 1]: float(tokens[index])
                    for index in range(2, len(tokens) - 1, 2)
                }
                sample = {
                    'Nanoseconds': int(metrics['ns/op']),
                    'AllocatedBytes': int(metrics['B/op']),
                    'Allocations': int(metrics['allocs/op']),
                    'Iterations': int(tokens[1]), 'Metrics': metrics,
                    'Round': iteration + 1,
                }
                series.setdefault(name, {'baseline': [], 'candidate': []})[side].append(sample)
                found += 1
            if found != 6:
                raise RuntimeError(f'expected six workloads in {log}, found {found}')
            logs.append({
                'round': iteration + 1, 'side': side, 'path': str(log),
                'sha256': hashlib.sha256(log.read_bytes()).hexdigest(),
            })
            print(f'Completed round {iteration + 1}/{args.rounds}, {side}', flush=True)
    for sides in series.values():
        sides['medians'] = {
            side: {
                metric: statistics.median(sample[metric] for sample in sides[side])
                for metric in ['Nanoseconds', 'AllocatedBytes', 'Allocations']
            }
            for side in ['baseline', 'candidate']
        }
    revisions = {
        side: subprocess.check_output(
            ['git', 'rev-parse', 'HEAD'], cwd=getattr(args, side), text=True,
        ).strip()
        for side in ['baseline', 'candidate']
    }
    sources = [
        'pkg/scheduler/actions/common/solvers/job_solver.go',
        'pkg/scheduler/plugins/nodelocalgreedy/generator.go',
        'pkg/scheduler/plugins/multinodegang/generator.go',
        'pkg/scheduler/actions/common/solvers/victim_search.go',
        'pkg/scheduler/actions/common/solvers/solution_quality.go',
        'pkg/scheduler/actions/common/solvers/solution_refinement.go',
        'pkg/scheduler/actions/common/solvers/search_fingerprint.go',
        'pkg/scheduler/actions/common/solvers/scenario_generator.go',
        'pkg/scheduler/actions/common/solvers/search_result.go',
        'pkg/scheduler/actions/common/solvers/victim_capacity.go',
        'pkg/scheduler/actions/common/solvers/stale_victims.go',
        'pkg/scheduler/actions/common/solvers/scenario/by_node_scenario.go',
        'pkg/scheduler/actions/utils/job_order_by_queue_clone.go',
        'pkg/scheduler/scheduler_util/priority_queue_clone.go',
    ]
    artifact = {
        'copyright': 'Copyright 2026 NVIDIA CORPORATION', 'license': 'Apache-2.0',
        'revisions': revisions, 'host': platform.platform(),
        'configuration': 'Existing benchmark defaults; session construction included; '
                         'packages serial (-p 1); alternating side order by round.',
        'budget': 'Existing default benchmark budgets; no overrides',
        'command': command, 'rounds': args.rounds, 'series': series, 'logs': logs,
        'source_hashes': {
            path: hashlib.sha256((args.candidate / path).read_bytes()).hexdigest()
            for path in sources if (args.candidate / path).exists()
        },
    }
    args.output.write_text(json.dumps(artifact, indent=2) + '\n')


if __name__ == '__main__':
    main()
