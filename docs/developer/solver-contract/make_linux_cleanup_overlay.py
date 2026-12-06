# Copyright 2026 NVIDIA CORPORATION
# SPDX-License-Identifier: Apache-2.0

"""Generate an identical teardown-only benchmark ablation for main and PR snapshots.

This does not edit the source checkout. Its Go overlay closes scoring pools and
clears sessions outside benchmark timers, and stops fake informers at benchmark
invocation cleanup. Existing scheduling expectations and timed Finish stay intact.
"""

import argparse
import hashlib
import json
import re
from pathlib import Path


MOCK_HELPER = 'pkg/scheduler/test_utils/test_utils.go'
BENCHMARK = 'pkg/scheduler/actions/integration_tests/reclaim/reclaim_benchmark_test.go'
POSTRUN_TARGET = 'pkg/scheduler/actions/integration_tests/reclaim/history_postrun_test.go'

INFORMER_OLD = '''\tctx := context.Background()
\tinformerFactory.Start(ctx.Done())
\tinformerFactory.WaitForCacheSync(ctx.Done())'''
INFORMER_NEW = '''\t// Diagnostic ablation: bound informer lifetime to this benchmark/test invocation.
\tcleanup, ok := controller.T.(interface{ Cleanup(func()) })
\tif !ok {
\t\tcontroller.T.Fatalf("cleanup ablation requires a reporter with Cleanup")
\t}
\tstopCh := make(chan struct{})
\tcleanup.Cleanup(func() {
\t\tclose(stopCh)
\t\tinformerFactory.Shutdown()
\t})
\tinformerFactory.Start(stopCh)
\tinformerFactory.WaitForCacheSync(stopCh)'''

CLEANUP_HELPER = '''
// cleanupBenchmarkSession excludes only teardown from the measured action cycle.
// Original controller Finish still runs in the original timed region and verifies
// existing scheduling expectations plus these exact teardown-only calls.
func cleanupBenchmarkSession(b *testing.B, ssn *framework.Session) {
\tb.StopTimer()
\tb.Helper()
\tmockCache, ok := ssn.Cache.(*cache.MockCache)
\tif !ok {
\t\tb.Fatalf("cleanup ablation expected *cache.MockCache, got %T", ssn.Cache)
\t}
\tif !ssn.Config.NoActions() {
\t\tmockCache.EXPECT().RecordJobStatusEvent(gomock.Any(), gomock.Any()).Return(nil).Times(len(ssn.ClusterInfo.PodGroupInfos))
\t}
\tmockCache.EXPECT().WaitForWorkers(gomock.Any()).Times(1)
\tframework.CloseSession(ssn)
\tb.StartTimer()
}
'''


def replace_exact(text, old, new, count=1):
    actual = text.count(old)
    if actual != count:
        raise ValueError(f'expected {count} copies of {old!r}, found {actual}')
    return text.replace(old, new)


def replacements(mock_text, benchmark_text):
    if 'context.' in mock_text.replace(INFORMER_OLD, ''):
        raise ValueError('unexpected additional context use; review import removal')
    mock_text = replace_exact(mock_text, '\t"context"\n', '')
    mock_text = replace_exact(mock_text, INFORMER_OLD, INFORMER_NEW)
    if 'cleanupBenchmarkSession' in benchmark_text:
        raise ValueError('benchmark already contains cleanup ablation')
    benchmark_text = replace_exact(
        benchmark_text,
        '\t"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"\n',
        '\t"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache"\n'
        '\t"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"\n')
    benchmark_text = replace_exact(
        benchmark_text, '\t\tctrl.Finish()\n',
        '\t\tcleanupBenchmarkSession(b, ssn)\n\t\tctrl.Finish()\n', count=2)
    return {MOCK_HELPER: mock_text, BENCHMARK: benchmark_text + CLEANUP_HELPER}


def digest(content):
    return hashlib.sha256(content.encode()).hexdigest()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--source', type=Path, required=True, help='checked-out repository snapshot')
    parser.add_argument('--artifacts', type=Path, required=True)
    parser.add_argument('--label', required=True)
    parser.add_argument('--postrun-test', type=Path, required=True,
                        help='identical diagnostic Go source used for all four binaries')
    args = parser.parse_args()
    if not re.fullmatch(r'[A-Za-z0-9_-]+', args.label):
        parser.error('--label must contain only letters, numbers, underscore or hyphen')
    source = args.source.resolve(strict=True)
    postrun = args.postrun_test.resolve(strict=True)
    diagnostic = postrun.read_text()
    if not re.search(r'^package reclaim\s*$', diagnostic, re.M) or 'func TestMain(' not in diagnostic:
        parser.error('--postrun-test must define package reclaim and TestMain')
    for path in (source / BENCHMARK).parent.glob('*_test.go'):
        if re.search(r'^func TestMain\s*\(', path.read_text(), re.M):
            parser.error('snapshot already defines TestMain: ' + str(path))
    if (source / POSTRUN_TARGET).exists():
        parser.error('postrun overlay target already exists: ' + POSTRUN_TARGET)
    originals = {name: (source / name).read_text() for name in [MOCK_HELPER, BENCHMARK]}
    try:
        generated = replacements(originals[MOCK_HELPER], originals[BENCHMARK])
    except ValueError as error:
        parser.error(str(error))
    artifacts = args.artifacts.resolve()
    artifacts.mkdir(parents=True, exist_ok=True)
    replacement_dir = artifacts / (args.label + '-cleanup-source')
    mapping = {}
    for relative, content in generated.items():
        destination = replacement_dir / relative
        destination.parent.mkdir(parents=True, exist_ok=True)
        destination.write_text(content)
        mapping[str(source / relative)] = str(destination)
    mapping[str(source / POSTRUN_TARGET)] = str(postrun)
    overlay = artifacts / (args.label + '-cleanup-overlay.json')
    overlay.write_text(json.dumps({'Replace': mapping}, indent=2) + '\n')
    metadata = {
        'source': str(source), 'label': args.label, 'overlay': str(overlay),
        'original_sha256': {name: digest(text) for name, text in originals.items()},
        'replacement_sha256': {name: digest(text) for name, text in generated.items()},
        'postrun_sha256': digest(diagnostic),
        'scope': [
            'Session CloseSession per iteration is excluded from benchmark timers.',
            'Original ctrl.Finish stays timed and verifies original expectations plus exact teardown calls.',
            'Informer stop and Shutdown run per benchmark invocation via reporter Cleanup.',
            'This does not change solver, policy, fixture, actions, or existing scheduling assertions.',
            'This is not a universal leak fix: independently owned DRA trackers are outside this ablation.',
        ],
    }
    (artifacts / (args.label + '-cleanup-overlay-metadata.json')).write_text(
        json.dumps(metadata, indent=2) + '\n')
    print(overlay)


if __name__ == '__main__':
    main()
