// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package scale_adjuster

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"

	"golang.org/x/exp/slices"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kai-scheduler/KAI-scheduler/pkg/nodescaleadjuster/scaler"
	"github.com/kai-scheduler/api/utilities/resources"
)

type ScaleAdjuster struct {
	client          client.Client
	scaler          *scaler.Scaler
	eventMutex      sync.Mutex
	calculator      *calculator
	namespace       string
	lastScaleUpTime int64
	coolDownTime    int64
	schedulerName   string
}

func NewScaleAdjuster(client client.Client, scaler *scaler.Scaler, namespace string,
	coolDownTime int64, gpuMemoryToFractionRatio float64, schedulerName string) *ScaleAdjuster {
	return &ScaleAdjuster{
		client,
		scaler,
		sync.Mutex{},
		newCalculator(gpuMemoryToFractionRatio),
		namespace,
		-1,
		coolDownTime,
		schedulerName,
	}
}

func (sa *ScaleAdjuster) Adjust() (bool, error) {
	sa.eventMutex.Lock()
	defer sa.eventMutex.Unlock()
	log.Println("Looking for pods to adjust..")

	remainingScalingPods, err := sa.removeUnneededScalingPods()
	if err != nil {
		log.Printf("Failed to remove unneeded scaling pods. err: %v", err)
		return false, err
	}
	if sa.isInCoolDown() {
		return true, nil
	}
	numCreatedPods, err := sa.createNewScalingPods(remainingScalingPods)
	if err != nil {
		return false, err
	}
	if numCreatedPods > 0 {
		log.Printf("Created %v scaling pods", numCreatedPods)
	}
	return false, nil
}

func (sa *ScaleAdjuster) removeUnneededScalingPods() (remainingPods []*corev1.Pod, err error) {
	pods := corev1.PodList{}
	err = sa.client.List(context.Background(), &pods, client.InNamespace(sa.namespace))
	if err != nil {
		err = fmt.Errorf("failed to list scaling pods. err: %v", err)
		log.Printf("%v", err)
		return nil, err
	}

	for index, pod := range pods.Items {
		if sa.scaler.IsScalingPodStillNeeded(&pod) {
			remainingPods = append(remainingPods, &pods.Items[index])
		} else {
			log.Printf("Deleting scaling pod: %v/%v", pod.Namespace, pod.Name)
			err = sa.scaler.DeleteScalingPod(&pod)
			if err != nil {
				return nil, err
			}
			sa.lastScaleUpTime = time.Now().Unix()
		}
	}

	return remainingPods, nil
}

func (sa *ScaleAdjuster) isInCoolDown() bool {
	if sa.lastScaleUpTime == -1 {
		return false
	}
	return time.Now().Unix()-sa.lastScaleUpTime < sa.coolDownTime
}

func (sa *ScaleAdjuster) createNewScalingPods(existingScalingPods []*corev1.Pod) (int, error) {
	pods, err := sa.getUnschedulableFractionalPods()
	if err != nil {
		return 0, fmt.Errorf("could not get unschedulable pods. err: %v", err)
	}

	log.Printf("Found %d unschedulable fractional pods", len(pods))

	numCreatedPods := 0
	for _, group := range groupByNodeConstraints(pods, existingScalingPods) {
		numCreatedPods += sa.createScalingPodsForGroup(group)
	}
	return numCreatedPods, nil
}

// createScalingPodsForGroup compares needed and requested devices inside one group only: a scaling pod
// adds nodes that match its own constraints, so it does not help pods with different ones.
func (sa *ScaleAdjuster) createScalingPodsForGroup(group *podGroup) int {
	numNeededDevices, podsToScale := sa.calculator.calculateNumNeededDevices(group.unschedulablePods)
	if numNeededDevices == 0 {
		log.Printf("No additional scaling pods are needed")
		return 0
	}
	numCreatedPods := 0
	for _, pod := range podsToScale {
		exists, err := sa.scaler.IsScalingPodExistsForUnschedulablePod(pod)
		if err != nil {
			log.Printf("Could not check scaling pod for %v/%v. err: %v",
				pod.Namespace, pod.Name, err)
			continue
		}
		if exists {
			continue
		}

		maxScalingDevicesPerNode := sa.calculator.calculateMaxScalingDevices(group.scalingPods)
		neededDevicesForPod, err := resources.GetNumGPUFractionDevices(pod)
		if err != nil {
			log.Printf("Could not get num needed devices for pod %v/%v. err: %v",
				pod.Namespace, pod.Name, err)
			continue
		}

		numScalingDevices := sa.calculator.calculateNumScalingDevices(group.scalingPods)
		if numNeededDevices > numScalingDevices || neededDevicesForPod > maxScalingDevicesPerNode {
			log.Printf("Creating a new scaling pod for %v/%v", pod.Namespace, pod.Name)
			scalingPod, err := sa.scaler.CreateScalingPod(pod)
			if err != nil {
				log.Printf("failed to create scaling pod for %v/%v. err: %v",
					pod.Namespace, pod.Name, err)
				continue
			}
			numCreatedPods += 1
			group.scalingPods = append(group.scalingPods, scalingPod)
		} else {
			log.Printf("Not creating a scaling pod for %v/%v (already scaling up)", pod.Namespace, pod.Name)
		}
	}
	return numCreatedPods
}

func (sa *ScaleAdjuster) getUnschedulableFractionalPods() ([]*corev1.Pod, error) {
	podsList := &corev1.PodList{}
	err := sa.client.List(context.Background(), podsList)
	if err != nil {
		log.Printf("Failed to list unschedulable pods. err: %v", err)
		return nil, err
	}

	var pods []*corev1.Pod
	for index, pod := range podsList.Items {
		if pod.Spec.NodeName != "" {
			continue
		}
		if pod.Spec.SchedulerName != sa.schedulerName {
			continue
		}
		if !resources.RequestsGPUFraction(&pod) {
			continue
		}
		if !isPodAlive(&pod) {
			continue
		}
		if !isPodUnschedulable(&pod) {
			continue
		}
		pods = append(pods, &podsList.Items[index])
	}

	return pods, nil
}

func isPodAlive(pod *corev1.Pod) bool {
	return !slices.Contains([]corev1.PodPhase{corev1.PodSucceeded, corev1.PodFailed}, pod.Status.Phase)
}

func isPodUnschedulable(pod *corev1.Pod) bool {
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodScheduled {
			return condition.Status == corev1.ConditionFalse &&
				condition.Reason == corev1.PodReasonUnschedulable
		}
	}
	return false
}
