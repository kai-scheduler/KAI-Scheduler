// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package nvfractions

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	admissionv1 "k8s.io/api/admission/v1"
	authenticationv1 "k8s.io/api/authentication/v1"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	"github.com/kai-scheduler/api/constants"
	"github.com/kai-scheduler/api/utilities/resources"
)

func nvFractionsRequestKey(container string) string {
	return resources.CalcGpuFractionAnnotationForContainer(container)
}

func nvFractionsLimitKey(container string) string {
	return resources.CalcGpuFractionLimitAnnotationForContainer(container)
}

func TestMutateConvertsLegacyGpuMemoryWithoutConfigmap(t *testing.T) {
	pod := &v1.Pod{
		ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{constants.GpuMemory: "2000"}},
		Spec:       v1.PodSpec{Containers: []v1.Container{{Name: "container-0"}}},
	}

	err := New("").Mutate(pod)
	assert.NoError(t, err)

	assert.NotEmpty(t, pod.Annotations[nvFractionsRequestKey("container-0")])
	// Decoupled from configmap: no volumes or configmap-backed env vars are added.
	assert.Empty(t, pod.Spec.Volumes)
	for _, container := range pod.Spec.Containers {
		for _, env := range container.Env {
			assert.Nil(t, env.ValueFrom)
		}
	}
}

func TestMutateComparesLegacyMemoryQuantities(t *testing.T) {
	for _, tt := range []struct {
		name      string
		value     string
		wantError bool
	}{
		{name: "canonical unit", value: "1Gi"},
		{name: "equivalent unit", value: "1024Mi"},
		{name: "equivalent bytes", value: "1073741824"},
		{name: "different quantity", value: "2Gi", wantError: true},
		{name: "invalid quantity", value: "invalid", wantError: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			pod := &v1.Pod{
				ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{
					constants.GpuMemory:                  "1024",
					nvFractionsRequestKey("container-0"): tt.value,
				}},
				Spec: v1.PodSpec{Containers: []v1.Container{{Name: "container-0"}}},
			}
			before := pod.DeepCopy()
			err := New("").Mutate(pod)
			if tt.wantError {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
				assert.NoError(t, New("").Validate(context.Background(), nil, pod))
			}
			assert.Equal(t, before.Annotations, pod.Annotations)
		})
	}
}

func TestMutateConvertsLegacyGpuMemoryForNamedContainer(t *testing.T) {
	pod := &v1.Pod{
		ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{
			constants.GpuMemory:                "2000",
			constants.GpuFractionContainerName: "container-1",
		}},
		Spec: v1.PodSpec{Containers: []v1.Container{{Name: "container-0"}, {Name: "container-1"}}},
	}

	err := New("").Mutate(pod)
	assert.NoError(t, err)

	assert.NotEmpty(t, pod.Annotations[nvFractionsRequestKey("container-1")])
	assert.Empty(t, pod.Annotations[nvFractionsRequestKey("container-0")])
}

func TestMutateNoOpWithoutFractionRequest(t *testing.T) {
	pod := &v1.Pod{Spec: v1.PodSpec{Containers: []v1.Container{{Name: "container-0"}}}}
	err := New("").Mutate(pod)
	assert.NoError(t, err)
	assert.Empty(t, pod.Annotations)
}

func TestMutateRejectsExistingTranslationTargets(t *testing.T) {
	const containerName = "init-container"
	tests := []struct {
		name        string
		annotations map[string]string
		wantSource  string
	}{
		{
			name: "memory request conflicts with existing request",
			annotations: map[string]string{
				constants.GpuMemory:                  "2000",
				nvFractionsRequestKey(containerName): "1Gi",
			},
			wantSource: constants.GpuMemory,
		},
		{
			name: "memory limit conflicts with existing limit",
			annotations: map[string]string{
				constants.GpuMemory:                  "2000",
				constants.GpuMemoryLimit:             "3000Mi",
				nvFractionsRequestKey(containerName): "2000Mi",
				nvFractionsLimitKey(containerName):   "4000Mi",
			},
			wantSource: constants.GpuMemoryLimit,
		},
		{
			name: "fraction limit conflicts with existing portion limit",
			annotations: map[string]string{
				constants.GpuFraction:      "0.5",
				constants.GpuFractionLimit: "0.8",
				resources.CalcGpuMemoryPortionLimitAnnotationForContainer(containerName): "0.9",
			},
			wantSource: constants.GpuFractionLimit,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pod := &v1.Pod{
				ObjectMeta: metav1.ObjectMeta{Annotations: tt.annotations},
				Spec: v1.PodSpec{
					InitContainers: []v1.Container{{Name: containerName}},
					Containers:     []v1.Container{{Name: "container-0"}},
				},
			}
			pod.Annotations[constants.GpuFractionContainerName] = containerName
			before := pod.DeepCopy()

			assert.ErrorContains(t, New("").Mutate(pod), tt.wantSource+" annotation conflicts with")
			assert.Equal(t, before.Annotations, pod.Annotations)
		})
	}
}

func TestMutateKeepsMatchingTranslation(t *testing.T) {
	tests := []struct {
		name        string
		annotations map[string]string
	}{
		{
			name: "memory request",
			annotations: map[string]string{
				constants.GpuMemory:                  "2000",
				nvFractionsRequestKey("container-0"): "2000Mi",
			},
		},
		{
			name: "memory limit",
			annotations: map[string]string{
				constants.GpuMemory:                  "2000",
				constants.GpuMemoryLimit:             "3000Mi",
				nvFractionsRequestKey("container-0"): "2000Mi",
				nvFractionsLimitKey("container-0"):   "3000Mi",
			},
		},
		{
			name: "fraction limit",
			annotations: map[string]string{
				constants.GpuFraction:      "0.5",
				constants.GpuFractionLimit: "0.8",
				resources.CalcGpuMemoryPortionLimitAnnotationForContainer("container-0"): "0.8",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pod := &v1.Pod{
				ObjectMeta: metav1.ObjectMeta{Annotations: tt.annotations},
				Spec:       v1.PodSpec{Containers: []v1.Container{{Name: "container-0"}}},
			}
			before := pod.DeepCopy()

			assert.NoError(t, New("").Mutate(pod))
			assert.Equal(t, before.Annotations, pod.Annotations)
			assert.NoError(t, New("").Validate(context.Background(), nil, pod))
		})
	}
}

func TestShorthandLimitsMutateAndValidate(t *testing.T) {
	tests := []struct {
		name            string
		annotations     map[string]string
		translatedKey   string
		translatedValue string
		wantErrContains string
	}{
		{
			name:            "fraction limit needs fraction",
			annotations:     map[string]string{constants.GpuFractionLimit: "0.8"},
			wantErrContains: "gpu-fraction.limit annotation can only be used together with the gpu-fraction annotation",
		},
		{
			name:            "memory limit needs memory",
			annotations:     map[string]string{constants.GpuMemoryLimit: "3000Mi"},
			wantErrContains: "gpu-memory.limit annotation can only be used together with the gpu-memory annotation",
		},
		{
			name: "fraction limit cannot use memory request",
			annotations: map[string]string{
				constants.GpuMemory:        "2000",
				constants.GpuFractionLimit: "0.8",
			},
			wantErrContains: "gpu-fraction.limit annotation can only be used together with the gpu-fraction annotation",
		},
		{
			name: "memory limit cannot use fraction request",
			annotations: map[string]string{
				constants.GpuFraction:    "0.5",
				constants.GpuMemoryLimit: "3000Mi",
			},
			wantErrContains: "gpu-memory.limit annotation can only be used together with the gpu-memory annotation",
		},
		{
			name: "fraction limit below request",
			annotations: map[string]string{
				constants.GpuFraction:      "0.5",
				constants.GpuFractionLimit: "0.4",
			},
			translatedKey:   resources.CalcGpuMemoryPortionLimitAnnotationForContainer("container-0"),
			translatedValue: "0.4",
			wantErrContains: "must be greater than or equal to gpu-fraction annotation value",
		},
		{
			name: "fraction limit above request",
			annotations: map[string]string{
				constants.GpuFraction:      "0.5",
				constants.GpuFractionLimit: "0.8",
			},
			translatedKey:   resources.CalcGpuMemoryPortionLimitAnnotationForContainer("container-0"),
			translatedValue: "0.8",
		},
		{
			name: "memory limit below request",
			annotations: map[string]string{
				constants.GpuMemory:      "2000",
				constants.GpuMemoryLimit: "1000Mi",
			},
			translatedKey:   nvFractionsLimitKey("container-0"),
			translatedValue: "1000Mi",
			wantErrContains: "must not be smaller than gpu-memory annotation value",
		},
		{
			name: "memory limit above request",
			annotations: map[string]string{
				constants.GpuMemory:      "2000",
				constants.GpuMemoryLimit: "3000Mi",
			},
			translatedKey:   nvFractionsLimitKey("container-0"),
			translatedValue: "3000Mi",
		},
		{
			name: "memory limit equal to request",
			annotations: map[string]string{
				constants.GpuMemory:      "2000",
				constants.GpuMemoryLimit: "2000Mi",
			},
			translatedKey:   nvFractionsLimitKey("container-0"),
			translatedValue: "2000Mi",
		},
		{
			name: "memory limit needs a unit",
			annotations: map[string]string{
				constants.GpuMemory:      "2000",
				constants.GpuMemoryLimit: "3000",
			},
			translatedKey:   nvFractionsLimitKey("container-0"),
			translatedValue: "3000",
			wantErrContains: "must be a positive Kubernetes memory quantity with a unit",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pod := &v1.Pod{
				ObjectMeta: metav1.ObjectMeta{Annotations: tt.annotations},
				Spec:       v1.PodSpec{Containers: []v1.Container{{Name: "container-0"}}},
			}
			assert.NoError(t, New("").Mutate(pod))
			if tt.translatedKey != "" {
				assert.Equal(t, tt.translatedValue, pod.Annotations[tt.translatedKey])
			}

			err := New("").Validate(context.Background(), nil, pod)
			if tt.wantErrContains != "" {
				assert.ErrorContains(t, err, tt.wantErrContains)
				return
			}
			assert.NoError(t, err)
		})
	}
}

func TestValidate(t *testing.T) {
	tests := []struct {
		name            string
		annotations     map[string]string
		wantErrContains string
	}{
		{
			name:        "valid nvfractions request",
			annotations: map[string]string{nvFractionsRequestKey("container-0"): "1Gi"},
		},
		{
			name:        "valid legacy gpu-fraction (portion) request",
			annotations: map[string]string{constants.GpuFraction: "0.5"},
		},
		{
			name:        "valid legacy gpu-memory request",
			annotations: map[string]string{constants.GpuMemory: "2000"},
		},
		{
			name: "valid legacy gpu-memory with matching container-name",
			annotations: map[string]string{
				constants.GpuMemory:                "2000",
				constants.GpuFractionContainerName: "container-0",
			},
		},
		{
			name: "rejects both gpu-fraction and gpu-memory",
			annotations: map[string]string{
				constants.GpuFraction: "0.5",
				constants.GpuMemory:   "2000",
			},
			wantErrContains: "cannot request both gpu-fraction and GPU memory request",
		},
		{
			name: "rejects container-name mismatch with nvfractions annotation",
			annotations: map[string]string{
				nvFractionsRequestKey("container-0"): "1Gi",
				constants.GpuFractionContainerName:   "other",
			},
			wantErrContains: "does not match container name",
		},
		{
			name:            "references missing container",
			annotations:     map[string]string{nvFractionsRequestKey("missing"): "1Gi"},
			wantErrContains: "not found in pod spec",
		},
		{
			name:        "no fraction request",
			annotations: map[string]string{},
		},
		{
			name:            "rejects non-quantity nvfractions request value",
			annotations:     map[string]string{nvFractionsRequestKey("container-0"): "not-a-quantity"},
			wantErrContains: "must be a valid Kubernetes memory quantity greater than 0",
		},
		{
			name:            "rejects non-quantity nvfractions request Nan",
			annotations:     map[string]string{nvFractionsRequestKey("container-0"): "NaN"},
			wantErrContains: "must be a valid Kubernetes memory quantity greater than 0",
		},
		{
			name:            "rejects empty nvfractions request value",
			annotations:     map[string]string{nvFractionsRequestKey("container-0"): ""},
			wantErrContains: "must be a valid Kubernetes memory quantity greater than 0",
		},
		{
			name:            "rejects zero nvfractions request value",
			annotations:     map[string]string{nvFractionsRequestKey("container-0"): "0"},
			wantErrContains: "must be a valid Kubernetes memory quantity greater than 0",
		},
		{
			name:            "rejects negative nvfractions request value",
			annotations:     map[string]string{nvFractionsRequestKey("container-0"): "-1Gi"},
			wantErrContains: "must be a valid Kubernetes memory quantity greater than 0",
		},
		{
			name:            "rejects non-quantity nvfractions limit value",
			annotations:     map[string]string{nvFractionsLimitKey("container-0"): "not-a-quantity"},
			wantErrContains: "must be a valid Kubernetes memory quantity greater than 0",
		},
		{
			name:            "rejects non-quantity nvfractions request Nan",
			annotations:     map[string]string{nvFractionsLimitKey("container-0"): "NaN"},
			wantErrContains: "must be a valid Kubernetes memory quantity greater than 0",
		},
		{
			name: "rejects nvfractions request greater than limit",
			annotations: map[string]string{
				nvFractionsRequestKey("container-0"): "2Gi",
				nvFractionsLimitKey("container-0"):   "1Gi",
			},
			wantErrContains: "request is greater than limit",
		},
		{
			name:            "rejects unknown nvfractions annotation suffix",
			annotations:     map[string]string{constants.NvFractionsAnnotationPrefix + "container-0.gpu-memory": "1Gi"},
			wantErrContains: "invalid NvFractions annotation key",
		},
		{
			name:            "rejects nvfractions annotation with empty container name",
			annotations:     map[string]string{nvFractionsRequestKey(""): "1Gi"},
			wantErrContains: "invalid NvFractions annotation key",
		},
		{
			name: "rejects nvfractions annotations on multiple containers",
			annotations: map[string]string{
				nvFractionsRequestKey("container-0"): "1Gi",
				nvFractionsRequestKey("container-1"): "1Gi",
			},
			wantErrContains: "doesn't support multiple containers",
		},
		{
			name: "rejects nvfractions request mismatching gpu-memory annotation",
			annotations: map[string]string{
				nvFractionsRequestKey("container-0"): "1Gi",
				constants.GpuMemory:                  "2000",
			},
			wantErrContains: "does not match",
		},
		{
			name: "rejects nvfractions limit combined with gpu-fraction",
			annotations: map[string]string{
				nvFractionsLimitKey("container-0"): "1Gi",
				constants.GpuFraction:              "0.5",
			},
			wantErrContains: "cannot combine",
		},
		{
			name:            "rejects non-numeric gpu-fraction value",
			annotations:     map[string]string{constants.GpuFraction: "half"},
			wantErrContains: "gpu-fraction",
		},
		{
			name:            "rejects non-numeric gpu-memory value",
			annotations:     map[string]string{constants.GpuMemory: "2Gi"},
			wantErrContains: "gpu-memory",
		},
		{
			name:            "rejects device count without fraction details",
			annotations:     map[string]string{constants.GpuFractionsNumDevices: "2"},
			wantErrContains: "cannot request multiple fractional devices",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pod := &v1.Pod{
				ObjectMeta: metav1.ObjectMeta{Annotations: tt.annotations},
				Spec:       v1.PodSpec{Containers: []v1.Container{{Name: "container-0"}, {Name: "container-1"}}},
			}

			err := New("").Validate(context.Background(), nil, pod)
			if tt.wantErrContains != "" {
				assert.ErrorContains(t, err, tt.wantErrContains)
				return
			}
			assert.NoError(t, err)
		})
	}
}

func TestValidateDeviceAnnotationAuthorization(t *testing.T) {
	const binderUsername = "system:serviceaccount:kai-scheduler:binder"
	deviceAnnotationKey := resources.CalcGpuVisibleDevicesAnnotationForContainer("container-0")
	podWithDeviceAnnotation := func(value string) *v1.Pod {
		return &v1.Pod{
			ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{
				nvFractionsRequestKey("container-0"): "1Gi",
				deviceAnnotationKey:                  value,
			}},
			Spec: v1.PodSpec{Containers: []v1.Container{{Name: "container-0"}}},
		}
	}

	t.Run("rejects create by non-binder", func(t *testing.T) {
		err := New(binderUsername).Validate(contextWithUser("alice"), nil, podWithDeviceAnnotation("GPU-0"))
		assert.ErrorContains(t, err, ".gpus.devices annotations may only be modified")
	})

	t.Run("allows create by binder", func(t *testing.T) {
		err := New(binderUsername).Validate(contextWithUser(binderUsername), nil, podWithDeviceAnnotation("GPU-0"))
		assert.NoError(t, err)
	})

	t.Run("allows init container annotation by binder", func(t *testing.T) {
		initContainerName := "init-container"
		pod := &v1.Pod{
			ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{
				nvFractionsRequestKey(initContainerName):                                 "1Gi",
				resources.CalcGpuVisibleDevicesAnnotationForContainer(initContainerName): "GPU-0",
			}},
			Spec: v1.PodSpec{
				InitContainers: []v1.Container{{Name: initContainerName}},
				Containers:     []v1.Container{{Name: "container-0"}},
			},
		}

		err := New(binderUsername).Validate(contextWithUser(binderUsername), nil, pod)
		assert.NoError(t, err)
	})

	t.Run("allows unchanged device annotation by non-binder", func(t *testing.T) {
		oldPod := podWithDeviceAnnotation("GPU-0")
		newPod := podWithDeviceAnnotation("GPU-0")
		newPod.Labels = map[string]string{"foo": "bar"}

		err := New(binderUsername).Validate(contextWithUser("alice"), oldPod, newPod)
		assert.NoError(t, err)
	})

	t.Run("rejects changed device annotation by non-binder", func(t *testing.T) {
		oldPod := podWithDeviceAnnotation("GPU-0")
		newPod := podWithDeviceAnnotation("GPU-1")

		err := New(binderUsername).Validate(contextWithUser("alice"), oldPod, newPod)
		assert.ErrorContains(t, err, ".gpus.devices annotations may only be modified")
	})
}

func TestValidateDeviceAnnotationValues(t *testing.T) {
	const binderUsername = "binder"
	tests := []struct {
		name            string
		annotations     map[string]string
		wantErrContains string
	}{
		{
			name: "device annotation without a fraction request",
			annotations: map[string]string{
				resources.CalcGpuVisibleDevicesAnnotationForContainer("container-0"): "GPU-0",
			},
		},
		{
			name: "device annotation alongside a request on the same container",
			annotations: map[string]string{
				nvFractionsRequestKey("container-0"):                                 "1Gi",
				resources.CalcGpuVisibleDevicesAnnotationForContainer("container-0"): "GPU-0",
			},
		},
		{
			name: "rejects device annotation on a container other than the requesting one",
			annotations: map[string]string{
				nvFractionsRequestKey("container-0"):                                 "1Gi",
				resources.CalcGpuVisibleDevicesAnnotationForContainer("container-1"): "GPU-0",
			},
			wantErrContains: "doesn't support multiple containers",
		},
		{
			name:            "rejects device annotation referencing a missing container",
			annotations:     map[string]string{resources.CalcGpuVisibleDevicesAnnotationForContainer("missing"): "GPU-0"},
			wantErrContains: "not found in pod spec",
		},
		{
			name:            "rejects device annotation with empty container name",
			annotations:     map[string]string{resources.CalcGpuVisibleDevicesAnnotationForContainer(""): "GPU-0"},
			wantErrContains: "invalid NvFractions annotation key",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pod := &v1.Pod{
				ObjectMeta: metav1.ObjectMeta{Annotations: tt.annotations},
				Spec:       v1.PodSpec{Containers: []v1.Container{{Name: "container-0"}, {Name: "container-1"}}},
			}

			err := New(binderUsername).Validate(contextWithUser(binderUsername), nil, pod)
			if tt.wantErrContains != "" {
				assert.ErrorContains(t, err, tt.wantErrContains)
				return
			}
			assert.NoError(t, err)
		})
	}
}

func contextWithUser(username string) context.Context {
	return admission.NewContextWithRequest(context.Background(), admission.Request{
		AdmissionRequest: admissionv1.AdmissionRequest{
			UserInfo: authenticationv1.UserInfo{Username: username},
		},
	})
}

func computeKey(suffix string) string {
	return constants.NvFractionsAnnotationPrefix + "container-0" + suffix
}

func fractionPod(annotations map[string]string) *v1.Pod {
	all := map[string]string{nvFractionsRequestKey("container-0"): "1Gi"}
	for key, value := range annotations {
		all[key] = value
	}
	return &v1.Pod{
		ObjectMeta: metav1.ObjectMeta{Annotations: all},
		Spec:       v1.PodSpec{Containers: []v1.Container{{Name: "container-0"}, {Name: "container-1"}}},
	}
}

// admit runs a pod through creation the way the webhooks do: mutation, then validation.
func admit(pod *v1.Pod) error {
	plugin := New("")
	if err := plugin.Mutate(pod); err != nil {
		return err
	}
	return plugin.Validate(context.Background(), nil, pod)
}

func TestValidateComputeOnCreate(t *testing.T) {
	smSharing := map[string]string{computeKey(constants.GpuComputeSharingModeSuffix): "sm-sharing"}
	timeSlicing := map[string]string{computeKey(constants.GpuComputeSharingModeSuffix): "time-slicing"}
	with := func(base map[string]string, extra map[string]string) map[string]string {
		merged := map[string]string{}
		for key, value := range base {
			merged[key] = value
		}
		for key, value := range extra {
			merged[key] = value
		}
		return merged
	}
	request, limit := computeKey(constants.GpuComputeRequestSuffix), computeKey(constants.GpuComputeLimitSuffix)

	tests := []struct {
		name            string
		annotations     map[string]string
		wantErrContains string
	}{
		{name: "time-slicing request", annotations: map[string]string{request: "0.29"}},
		{name: "time-slicing request, explicit mode", annotations: with(timeSlicing, map[string]string{request: "0.01"})},
		{name: "sm-sharing guaranteed", annotations: with(smSharing, map[string]string{request: "2", limit: "2"})},
		{name: "sm-sharing burstable", annotations: with(smSharing, map[string]string{request: "2", limit: "4"})},
		{name: "sm-sharing request only", annotations: with(smSharing, map[string]string{request: "2"})},
		{name: "compute with a memory limit only", annotations: map[string]string{
			nvFractionsLimitKey("container-0"): "1Gi", request: "0.5"}},

		{name: "time-slicing request of one", annotations: map[string]string{request: "1"},
			wantErrContains: "must be a decimal in (0, 1) under time-slicing"},
		{name: "time-slicing request of 1.0", annotations: map[string]string{request: "1.0"},
			wantErrContains: "must be a decimal in (0, 1) under time-slicing"},
		{name: "time-slicing request above one", annotations: map[string]string{request: "1.5"},
			wantErrContains: "must be a decimal in (0, 1) under time-slicing"},
		{name: "time-slicing zero request", annotations: map[string]string{request: "0"},
			wantErrContains: "must be a decimal in (0, 1) under time-slicing"},
		{name: "time-slicing too many decimals", annotations: map[string]string{request: "0.295"},
			wantErrContains: "must be a decimal in (0, 1) under time-slicing"},
		{name: "time-slicing request not a number", annotations: map[string]string{request: "abc"},
			wantErrContains: "must be a decimal in (0, 1) under time-slicing"},
		{name: "time-slicing limit, default mode", annotations: map[string]string{request: "0.5", limit: "0.5"},
			wantErrContains: "gpu-compute.limit is not supported with time-slicing"},
		{name: "time-slicing limit, explicit mode", annotations: with(timeSlicing, map[string]string{request: "0.5", limit: "0.5"}),
			wantErrContains: "gpu-compute.limit is not supported with time-slicing"},
		{name: "sm-sharing request not an integer", annotations: with(smSharing, map[string]string{request: "1.5"}),
			wantErrContains: "must be a positive integer number of chunks under sm-sharing"},
		{name: "sm-sharing zero request", annotations: with(smSharing, map[string]string{request: "0"}),
			wantErrContains: "must be a positive integer number of chunks under sm-sharing"},
		{name: "sm-sharing negative request", annotations: with(smSharing, map[string]string{request: "-1"}),
			wantErrContains: "must be a positive integer number of chunks under sm-sharing"},
		{name: "sm-sharing request not a number", annotations: with(smSharing, map[string]string{request: "abc"}),
			wantErrContains: "must be a positive integer number of chunks under sm-sharing"},
		{name: "sm-sharing limit not an integer", annotations: with(smSharing, map[string]string{request: "1", limit: "1.5"}),
			wantErrContains: "must be a positive integer number of chunks under sm-sharing"},
		{name: "sm-sharing limit without request", annotations: with(smSharing, map[string]string{limit: "2"}),
			wantErrContains: "gpu-compute.limit requires gpu-compute.request"},
		{name: "sm-sharing request above limit",
			annotations:     with(smSharing, map[string]string{request: "4", limit: "2"}),
			wantErrContains: "gpu-compute.request must not exceed gpu-compute.limit"},
		{name: "compute on a container other than the fraction container",
			annotations: map[string]string{
				constants.NvFractionsAnnotationPrefix + "container-1" + constants.GpuComputeRequestSuffix: "0.5"},
			wantErrContains: "multiple containers"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := admit(fractionPod(tt.annotations))
			if tt.wantErrContains != "" {
				assert.ErrorContains(t, err, tt.wantErrContains)
				return
			}
			assert.NoError(t, err)
		})
	}

	t.Run("compute without a memory fraction", func(t *testing.T) {
		pod := &v1.Pod{
			ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{request: "0.5"}},
			Spec:       v1.PodSpec{Containers: []v1.Container{{Name: "container-0"}}},
		}
		assert.ErrorContains(t, admit(pod), "gpu-compute.request requires a GPU memory fraction")
	})

	t.Run("compute on a whole GPU pod", func(t *testing.T) {
		pod := &v1.Pod{
			ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{request: "0.5"}},
			Spec: v1.PodSpec{Containers: []v1.Container{{
				Name: "container-0",
				Resources: v1.ResourceRequirements{
					Limits: v1.ResourceList{constants.NvidiaGpuResource: resource.MustParse("1")},
				},
			}}},
		}
		assert.ErrorContains(t, admit(pod), "gpu-compute.request requires a GPU memory fraction")
	})
}

func TestOneFractionContainerPerPod(t *testing.T) {
	twoContainers := map[string]string{
		nvFractionsRequestKey("container-0"): "1Gi",
		nvFractionsRequestKey("container-1"): "1Gi",
	}
	t.Run("two fraction containers are rejected by the mutator", func(t *testing.T) {
		assert.ErrorContains(t, New("").Mutate(fractionPod(twoContainers)), "doesn't support multiple containers")
	})
	t.Run("two fraction containers are rejected by the validator", func(t *testing.T) {
		assert.ErrorContains(t, New("").Validate(context.Background(), nil, fractionPod(twoContainers)),
			"doesn't support multiple containers")
	})
	t.Run("a fraction container next to a whole GPU request is rejected", func(t *testing.T) {
		pod := fractionPod(nil)
		pod.Spec.Containers[1].Resources.Limits = v1.ResourceList{constants.NvidiaGpuResource: resource.MustParse("1")}
		assert.ErrorContains(t, admit(pod), "cannot have both GPU fraction request and whole GPU resource")
	})
}

func TestMutateSetsComputeShareable(t *testing.T) {
	mode := computeKey(constants.GpuComputeSharingModeSuffix)
	request, limit, shareable := computeKey(constants.GpuComputeRequestSuffix),
		computeKey(constants.GpuComputeLimitSuffix), computeKey(constants.GpuComputeShareableSuffix)

	tests := []struct {
		name          string
		annotations   map[string]string
		wantShareable string
	}{
		{name: "sm-sharing request equals limit", annotations: map[string]string{mode: "sm-sharing", request: "2", limit: "2"},
			wantShareable: "false"},
		{name: "sm-sharing request below limit", annotations: map[string]string{mode: "sm-sharing", request: "2", limit: "4"},
			wantShareable: "true"},
		{name: "sm-sharing request alone", annotations: map[string]string{mode: "sm-sharing", request: "2"},
			wantShareable: "true"},
		{name: "sm-sharing with legacy gpu-fraction",
			annotations:   map[string]string{constants.GpuFraction: "0.5", mode: "sm-sharing", request: "2", limit: "2"},
			wantShareable: "false"},
		{name: "time-slicing request, default mode", annotations: map[string]string{request: "0.5"}},
		{name: "time-slicing request, explicit mode", annotations: map[string]string{mode: "time-slicing", request: "0.5"}},
		{name: "memory only, default mode", annotations: map[string]string{}},
		{name: "memory only, time-slicing", annotations: map[string]string{mode: "time-slicing"}},
		{name: "memory only, sm-sharing", annotations: map[string]string{mode: "sm-sharing"}},
		{name: "invalid compute is left to validation", annotations: map[string]string{mode: "sm-sharing", request: "abc"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pod := fractionPod(tt.annotations)
			assert.NoError(t, New("").Mutate(pod))
			got, found := pod.Annotations[shareable]
			if tt.wantShareable == "" {
				assert.False(t, found, "shareable must not be set, got %q", got)
			} else {
				assert.Equal(t, tt.wantShareable, got)
			}

			// The mutating webhook is reinvoked when another webhook changes the pod: admission's own value must stay.
			assert.NoError(t, New("").Mutate(pod))
			assert.Equal(t, got, pod.Annotations[shareable])
		})
	}
}

// An incoming .gpu-compute.shareable is never trusted: admission recomputes it, or drops it when it does not apply.
func TestMutateOverridesIncomingShareable(t *testing.T) {
	mode := computeKey(constants.GpuComputeSharingModeSuffix)
	request, limit, shareable := computeKey(constants.GpuComputeRequestSuffix),
		computeKey(constants.GpuComputeLimitSuffix), computeKey(constants.GpuComputeShareableSuffix)
	otherContainer := constants.NvFractionsAnnotationPrefix + "container-1" + constants.GpuComputeShareableSuffix

	tests := []struct {
		name          string
		annotations   map[string]string
		wantShareable string
	}{
		{name: "sm-sharing no burst, wrong value",
			annotations: map[string]string{mode: "sm-sharing", request: "2", limit: "2", shareable: "true"}, wantShareable: "false"},
		{name: "sm-sharing burstable, wrong value",
			annotations: map[string]string{mode: "sm-sharing", request: "2", limit: "4", shareable: "false"}, wantShareable: "true"},
		{name: "sm-sharing, not a boolean",
			annotations: map[string]string{mode: "sm-sharing", request: "2", shareable: "maybe"}, wantShareable: "true"},
		{name: "time-slicing", annotations: map[string]string{request: "0.5", shareable: "true"}},
		{name: "memory only", annotations: map[string]string{shareable: "false"}},
		{name: "sm-sharing without compute", annotations: map[string]string{mode: "sm-sharing", shareable: "true"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pod := fractionPod(tt.annotations)
			assert.NoError(t, New("").Mutate(pod))
			got, found := pod.Annotations[shareable]
			if tt.wantShareable == "" {
				assert.False(t, found, "shareable must be dropped, got %q", got)
			} else {
				assert.Equal(t, tt.wantShareable, got)
			}
		})
	}

	t.Run("on another container", func(t *testing.T) {
		pod := fractionPod(map[string]string{mode: "sm-sharing", request: "2", otherContainer: "true"})
		assert.NoError(t, New("").Mutate(pod))
		assert.NotContains(t, pod.Annotations, otherContainer)
	})
	t.Run("pod without a fraction request", func(t *testing.T) {
		pod := &v1.Pod{
			ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{shareable: "true"}},
			Spec:       v1.PodSpec{Containers: []v1.Container{{Name: "container-0"}}},
		}
		assert.NoError(t, New("").Mutate(pod))
		assert.NotContains(t, pod.Annotations, shareable)
	})
}

// Memory-only fractions are not affected by compute fractions: no mutation, no new rejection.
func TestMemoryOnlyFractionAdmittedAsBefore(t *testing.T) {
	mode := computeKey(constants.GpuComputeSharingModeSuffix)
	tests := []struct {
		name        string
		annotations map[string]string
	}{
		{name: "nvfractions memory, default mode", annotations: map[string]string{nvFractionsRequestKey("container-0"): "1Gi"}},
		{name: "nvfractions memory, time-slicing", annotations: map[string]string{
			nvFractionsRequestKey("container-0"): "1Gi", mode: "time-slicing"}},
		{name: "nvfractions memory, sm-sharing", annotations: map[string]string{
			nvFractionsRequestKey("container-0"): "1Gi", mode: "sm-sharing"}},
		{name: "nvfractions memory with limit, sm-sharing", annotations: map[string]string{
			nvFractionsRequestKey("container-0"): "1Gi", nvFractionsLimitKey("container-0"): "2Gi", mode: "sm-sharing"}},
		{name: "legacy gpu-fraction, default mode", annotations: map[string]string{constants.GpuFraction: "0.5"}},
		{name: "legacy gpu-fraction, sm-sharing", annotations: map[string]string{
			constants.GpuFraction: "0.5", mode: "sm-sharing"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pod := &v1.Pod{
				ObjectMeta: metav1.ObjectMeta{Annotations: tt.annotations},
				Spec:       v1.PodSpec{Containers: []v1.Container{{Name: "container-0"}}},
			}
			want := pod.DeepCopy().Annotations
			assert.NoError(t, admit(pod))
			assert.Equal(t, want, pod.Annotations)
		})
	}
}

func TestValidateComputeImmutable(t *testing.T) {
	request, limit, shareable := computeKey(constants.GpuComputeRequestSuffix),
		computeKey(constants.GpuComputeLimitSuffix), computeKey(constants.GpuComputeShareableSuffix)
	mode := computeKey(constants.GpuComputeSharingModeSuffix)
	burstable := map[string]string{mode: "sm-sharing", request: "2", limit: "4", shareable: "true"}
	without := func(annotations map[string]string, key string) map[string]string {
		result := map[string]string{}
		for k, v := range annotations {
			if k != key {
				result[k] = v
			}
		}
		return result
	}
	changed := func(annotations map[string]string, key, value string) map[string]string {
		result := without(annotations, "")
		result[key] = value
		return result
	}

	tests := []struct {
		name            string
		oldAnnotations  map[string]string
		newAnnotations  map[string]string
		wantErrContains string
	}{
		{name: "unchanged", oldAnnotations: burstable, newAnnotations: burstable},
		{name: "memory request is not a compute key", oldAnnotations: map[string]string{request: "0.29"},
			newAnnotations: map[string]string{request: "0.29", nvFractionsRequestKey("container-0"): "1Gi"}},
		{name: "request added", oldAnnotations: map[string]string{},
			newAnnotations: map[string]string{request: "0.29"}, wantErrContains: request},
		{name: "request changed", oldAnnotations: map[string]string{request: "0.29"},
			newAnnotations: map[string]string{request: "0.3"}, wantErrContains: request},
		{name: "request removed", oldAnnotations: map[string]string{request: "0.29"},
			newAnnotations: map[string]string{}, wantErrContains: request},
		{name: "limit added", oldAnnotations: without(burstable, limit),
			newAnnotations: burstable, wantErrContains: limit},
		{name: "limit changed", oldAnnotations: burstable,
			newAnnotations: changed(burstable, limit, "8"), wantErrContains: limit},
		{name: "limit removed", oldAnnotations: burstable,
			newAnnotations: without(burstable, limit), wantErrContains: limit},
		{name: "shareable added", oldAnnotations: without(burstable, shareable),
			newAnnotations: burstable, wantErrContains: shareable},
		{name: "shareable changed", oldAnnotations: burstable,
			newAnnotations: changed(burstable, shareable, "false"), wantErrContains: shareable},
		{name: "shareable removed", oldAnnotations: burstable,
			newAnnotations: without(burstable, shareable), wantErrContains: shareable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			oldPod, pod := fractionPod(tt.oldAnnotations), fractionPod(tt.newAnnotations)
			err := New("").Validate(context.Background(), oldPod, pod)
			if tt.wantErrContains != "" {
				assert.ErrorContains(t, err, tt.wantErrContains)
				assert.ErrorContains(t, err, "immutable after pod creation")
				return
			}
			assert.NoError(t, err)
		})
	}
}
