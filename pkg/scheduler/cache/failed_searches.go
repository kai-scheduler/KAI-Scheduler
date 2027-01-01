// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package cache

import (
	"sync"
	"time"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
)

// failedSearches remembers, per action and search shape, the scenario searches that found no solution,
// so that the action skips the jobs of that shape until the backoff ends or a search for one of them
// succeeds. Jobs of one shape search alike, so they share the backoff: twins a workload submits
// together, and the PodGroup a controller creates in place of one it gave up on.
type failedSearches struct {
	mutex   sync.Mutex
	records map[failedSearchKey]*failedSearch
	now     func() time.Time
}

type failedSearchKey struct {
	action string
	shape  string
}

type failedSearch struct {
	failures int
	until    time.Time
	// keep is how long after its backoff ends a shape that no job has any more is remembered: a job of
	// that shape created meanwhile continues the doubling instead of starting over.
	keep time.Duration
}

func newFailedSearches(now func() time.Time) *failedSearches {
	return &failedSearches{records: map[failedSearchKey]*failedSearch{}, now: now}
}

// record starts or extends the backoff of the job's search shape for action: minBackoff after its first
// failed search, doubled after each further one, up to maxBackoff.
func (fs *failedSearches) record(action string, job *podgroup_info.PodGroupInfo, minBackoff, maxBackoff time.Duration) {
	fs.mutex.Lock()
	defer fs.mutex.Unlock()

	key := failedSearchKey{action: action, shape: job.GetSearchShapeKey()}
	search, found := fs.records[key]
	if !found {
		search = &failedSearch{}
		fs.records[key] = search
	}
	backoff := minBackoff
	for range search.failures {
		// 2*backoff > maxBackoff, without overflowing.
		if backoff > maxBackoff-backoff {
			backoff = maxBackoff
			break
		}
		backoff *= 2
	}
	search.failures++
	search.until = fs.now().Add(backoff)
	search.keep = maxBackoff
}

// clear ends the backoff of the job's search shape for action.
func (fs *failedSearches) clear(action string, job *podgroup_info.PodGroupInfo) {
	fs.mutex.Lock()
	defer fs.mutex.Unlock()
	delete(fs.records, failedSearchKey{action: action, shape: job.GetSearchShapeKey()})
}

// mark sets SearchBackoffUntil on the jobs whose shape is still in a backoff, and forgets the shapes no
// job has had since a maximum backoff after their backoff ended.
func (fs *failedSearches) mark(podGroups map[common_info.PodGroupID]*podgroup_info.PodGroupInfo) {
	fs.mutex.Lock()
	defer fs.mutex.Unlock()

	if len(fs.records) == 0 {
		return
	}
	// Only a job with a pending pod has a search to skip.
	jobsByShape := map[string][]*podgroup_info.PodGroupInfo{}
	for _, job := range podGroups {
		if job.GetNumPendingTasks() == 0 {
			continue
		}
		shape := job.GetSearchShapeKey()
		jobsByShape[shape] = append(jobsByShape[shape], job)
	}

	now := fs.now()
	for key, search := range fs.records {
		jobs := jobsByShape[key.shape]
		if len(jobs) == 0 {
			if !now.Before(search.until) && now.Sub(search.until) >= search.keep {
				delete(fs.records, key)
			}
			continue
		}
		if !now.Before(search.until) {
			continue
		}
		for _, job := range jobs {
			if job.SearchBackoffUntil == nil {
				job.SearchBackoffUntil = map[string]time.Time{}
			}
			job.SearchBackoffUntil[key.action] = search.until
		}
	}
}
