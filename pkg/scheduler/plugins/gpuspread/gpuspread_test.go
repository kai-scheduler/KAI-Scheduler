// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package gpuspread

import (
	"fmt"
	"testing"

	v1 "k8s.io/api/core/v1"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/log"
)

const fakeNodeName = "node"

func TestGpuSpread(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "GpuSpread Suite")
}

var _ = Describe("GpuSpread scoring", func() {
	cases := map[string]struct {
		totalMem      int64
		usedMem       int64
		gpuIdx        string
		expectedScore float64
		expectedErr   error
	}{
		"Whole GPU": {
			totalMem:      1024,
			usedMem:       0,
			gpuIdx:        pod_info.WholeGpuIndicator,
			expectedScore: 1,
		},
		"Free GPU": {
			totalMem:      1024,
			usedMem:       0,
			gpuIdx:        "1000",
			expectedScore: 1,
		},
		"Half allocated GPU": {
			totalMem:      1024,
			usedMem:       512,
			gpuIdx:        "1000",
			expectedScore: 0.5,
		},
		"Fully allocated GPU": {
			totalMem:      1024,
			usedMem:       1024,
			gpuIdx:        "1000",
			expectedScore: 0,
		},
		"Corrupted GPU memory": {
			totalMem:      0,
			usedMem:       0,
			gpuIdx:        "1000",
			expectedScore: 0,
			expectedErr:   fmt.Errorf("node <%s> has invalid GPU memory", fakeNodeName),
		},
		"Unsupported GPU memory": {
			totalMem:      50,
			usedMem:       0,
			gpuIdx:        "1000",
			expectedScore: 0,
			expectedErr:   fmt.Errorf("node <%s> has invalid GPU memory", fakeNodeName),
		},
	}

	task := pod_info.NewTaskInfo(&v1.Pod{}, resource_info.NewResourceVectorMap())

	for caseName, caseSpec := range cases {
		caseName := caseName
		caseSpec := caseSpec
		It(caseName, func() {
			nodeInfo := createFakeSingleGpuNodeInfo(caseSpec.totalMem, caseSpec.usedMem)

			actualScore, err := gpuOrderFn(task, nodeInfo, caseSpec.gpuIdx)
			if caseSpec.expectedErr != nil {
				Expect(err).To(Equal(caseSpec.expectedErr))
			} else {
				Expect(err).To(Not(HaveOccurred()))
			}

			if actualScore != caseSpec.expectedScore {
				fmt.Printf("Expected score: %f, actual score: %f\n", caseSpec.expectedScore, actualScore)
				Expect(false).To(Equal(true))
			}
		})
	}
})

var _ = Describe("GpuSpread plugin", func() {
	var (
		previousInfraLogger  log.SchedulerLogger
		previousStatusLogger log.SchedulerLogger
	)

	BeforeEach(func() {
		// Level 7 enables the estimate log. The loggers are process-wide, so
		// other specs need the previous ones restored afterwards.
		previousInfraLogger = log.InfraLogger
		previousStatusLogger = log.StatusUpdaterLogger
		Expect(log.InitLoggers(7, true)).To(Succeed())
	})

	AfterEach(func() {
		log.InfraLogger = previousInfraLogger
		log.StatusUpdaterLogger = previousStatusLogger
	})

	It("registers the GPU order function and logs a fractional score", func() {
		plugin := New(framework.PluginArguments{})
		Expect(plugin.Name()).To(Equal("gpuspread"))

		ssn := &framework.Session{}
		plugin.OnSessionOpen(ssn)
		Expect(ssn.GpuOrderFns).To(HaveLen(1))

		task := pod_info.NewTaskInfo(&v1.Pod{}, resource_info.NewResourceVectorMap())
		task.Namespace = "team-a"
		task.Name = "train"
		nodeInfo := createFakeSingleGpuNodeInfo(1024, 768)

		score, err := ssn.GpuOrderFns[0](task, nodeInfo, "1000")
		Expect(err).NotTo(HaveOccurred())
		Expect(score).To(Equal(0.25))

		wholeScore, err := ssn.GpuOrderFns[0](task, nodeInfo, pod_info.WholeGpuIndicator)
		Expect(err).NotTo(HaveOccurred())
		Expect(wholeScore).To(Equal(float64(1)))

		plugin.OnSessionClose(ssn)
		Expect(ssn.GpuOrderFns).To(HaveLen(1))
	})
})

func createFakeSingleGpuNodeInfo(totalGpuMem int64, usedGpuMem int64) *node_info.NodeInfo {
	return &node_info.NodeInfo{
		Name:                   fakeNodeName,
		MemoryOfEveryGpuOnNode: totalGpuMem,
		GpuSharingNodeInfo: node_info.GpuSharingNodeInfo{
			UsedSharedGPUsMemory: map[string]int64{
				"1000": usedGpuMem,
			},
		},
	}
}
