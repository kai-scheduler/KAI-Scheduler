// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package binding

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/kai-scheduler/KAI-scheduler/pkg/apis/scheduling/v1alpha2"
	rrmock "github.com/kai-scheduler/KAI-scheduler/pkg/binder/binding/resourcereservation/mock"
	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/common"
	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/common/gpusharingconfigmap"
	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/plugins"
	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/plugins/gpusharing"
	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/plugins/hamicore"
	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/plugins/nvfractions"
	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/plugins/state"
	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/common/constants"
	"github.com/kai-scheduler/KAI-scheduler/pkg/common/resources"
)

func TestBindAppliesPluginConfigMaps(t *testing.T) {
	for _, scenario := range []string{"new", "retry", "legacy new", "legacy retry", "direct env", "CDI", "nvfractions", "hami failure", "apply failure"} {
		t.Run(scenario, func(t *testing.T) {
			pod := &v1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Name: "pod", Namespace: "ns", UID: "uid",
					Annotations: map[string]string{
						constants.GpuSharingConfigMapAnnotation: "sharing",
						constants.GpuFractionContainerName:      "gpu",
					},
				},
				Spec: v1.PodSpec{Containers: []v1.Container{{
					Name: "gpu",
					Env: []v1.EnvVar{{
						Name: constants.NvidiaVisibleDevices,
						ValueFrom: &v1.EnvVarSource{ConfigMapKeyRef: &v1.ConfigMapKeySelector{
							LocalObjectReference: v1.LocalObjectReference{Name: "sharing-0"},
							Key:                  constants.NvidiaVisibleDevices,
						}},
					}},
				}}},
			}
			legacy := scenario == "legacy new" || scenario == "legacy retry"
			if legacy {
				pod.Spec.Containers[0].Env[0].ValueFrom.ConfigMapKeyRef.Key = "RUNAI-VISIBLE-DEVICES"
			}

			devicesConfigMap := "sharing-0"
			if scenario == "direct env" {
				pod.Spec.Containers[0].Env = nil
				devicesConfigMap = "sharing-0-evar"
			}
			devices := "0"
			if scenario == "CDI" {
				devices = "k8s.device-plugin.nvidia.com/gpu=0"
			}

			node := &v1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", Labels: map[string]string{constants.NvidiaGpuMemory: "1000"}}}
			// GPU sharing accepts floats, HAMi requires an integer.
			if scenario == "hami failure" {
				node.Labels[constants.NvidiaGpuMemory] = "1000.5"
			}
			request := &v1alpha2.BindRequest{Spec: v1alpha2.BindRequestSpec{
				SelectedNode: "node", SelectedGPUGroups: []string{"group"},
				ReceivedResourceType: common.ReceivedTypeFraction,
				ReceivedGPU:          &v1alpha2.ReceivedGPU{Count: 1, Portion: "0.5"},
			}}
			storage := fake.NewClientBuilder().WithObjects(pod).Build()
			if scenario == "retry" || scenario == "legacy retry" {
				require.NoError(t, storage.Create(t.Context(), gpusharingconfigmap.NewFractionalConfigMap(pod, "sharing-0", map[string]string{
					"RUNAI-VISIBLE-DEVICES": "old", "keep": "value",
				})))
			}
			expectedCreates := 2
			if scenario == "nvfractions" {
				expectedCreates = 0
			}
			creates, patches, binds := 0, 0, 0
			kubeClient := interceptor.NewClient(storage, interceptor.Funcs{
				Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					if _, ok := obj.(*v1.ConfigMap); ok {
						return fmt.Errorf("unexpected cached ConfigMap read")
					}
					return c.Get(ctx, key, obj, opts...)
				},
				Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
					if cm, ok := obj.(*v1.ConfigMap); ok {
						creates++
						if scenario == "apply failure" {
							return fmt.Errorf("apply failed")
						}
						if cm.Name == "sharing-0-evar" {
							require.Equal(t, map[string]string{constants.NvidiaVisibleDevices: devices}, cm.Data)
						}
						if cm.Name == devicesConfigMap {
							require.Equal(t, devices, cm.Data[constants.NvidiaVisibleDevices])
						}
						if cm.Name == "sharing-0" {
							if legacy {
								require.Equal(t, devices, cm.Data["RUNAI-VISIBLE-DEVICES"])
							} else {
								require.NotContains(t, cm.Data, "RUNAI-VISIBLE-DEVICES")
							}

							require.Equal(t, "0.5", cm.Data[common.GPUPortion])
							require.Equal(t, "500m", cm.Data[common.CudaDeviceMemoryLimit])
							if legacy {
								require.Equal(t, devices, cm.Data["RUNAI-VISIBLE-DEVICES"])
							}

						}
					}
					return c.Create(ctx, obj, opts...)
				},
				Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
					if _, ok := obj.(*v1.ConfigMap); ok {
						patches++
					}
					return c.Patch(ctx, obj, patch, opts...)
				},
				SubResource: func(c client.WithWatch, name string) client.SubResourceClient {
					binds++
					require.Equal(t, expectedCreates, creates)
					storedPod := &v1.Pod{}
					require.NoError(t, storage.Get(t.Context(), client.ObjectKeyFromObject(pod), storedPod))
					require.Equal(t, common.ReceivedTypeFraction, storedPod.Annotations[constants.ReceivedResourceType])
					return &test_utils.FakeSubResourceClient{}
				},
			})
			rrs := rrmock.NewMockInterface(gomock.NewController(t))
			rrs.EXPECT().SyncForNode(gomock.Any(), "node").Return(nil)
			rrs.EXPECT().ReserveGpuDevice(gomock.Any(), gomock.Any(), "node", gomock.Any()).Return("0", nil)
			chain := plugins.New()
			if scenario == "nvfractions" {
				chain.RegisterPlugin(nvfractions.New(false))
			} else {
				chain.RegisterPlugin(gpusharing.New(kubeClient, scenario == "CDI", false))
				chain.RegisterPlugin(hamicore.New())
			}
			binder := NewBinder(kubeClient, storage, rrs, chain)
			err := binder.Bind(t.Context(), pod, node, request)
			switch scenario {
			case "nvfractions":
				require.NoError(t, err)
				require.Zero(t, creates)
				require.Zero(t, patches)
				require.Equal(t, 1, binds)
			case "hami failure":
				require.ErrorContains(t, err, "hamicore")
				require.Zero(t, creates)
				require.Zero(t, binds)
			case "apply failure":
				require.ErrorContains(t, err, "apply failed")
				require.Zero(t, binds)
			default:
				require.NoError(t, err)
				require.Equal(t, 2, creates)
				require.Equal(t, 1, binds)
				cm := &v1.ConfigMap{}
				require.NoError(t, storage.Get(t.Context(), client.ObjectKey{Namespace: "ns", Name: "sharing-0"}, cm))
				require.Equal(t, "500m", cm.Data[common.CudaDeviceMemoryLimit])
				if legacy {
					require.Equal(t, devices, cm.Data["RUNAI-VISIBLE-DEVICES"])
				}

				if scenario == "retry" || scenario == "legacy retry" {
					require.Equal(t, 1, patches)
					if legacy {
						require.Equal(t, devices, cm.Data["RUNAI-VISIBLE-DEVICES"])
					} else {
						require.Equal(t, "old", cm.Data["RUNAI-VISIBLE-DEVICES"])
					}
					require.Equal(t, "value", cm.Data["keep"])
				} else {
					require.Zero(t, patches)
				}
			}
		})
	}
}

func TestApplyBindingContextPreservesPluginEnvVars(t *testing.T) {
	pod := &v1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "pod", Namespace: "ns", Annotations: map[string]string{
			constants.GpuSharingConfigMapAnnotation: "sharing",
		}},
		Spec: v1.PodSpec{Containers: []v1.Container{{Name: "gpu"}}},
	}
	envVars := map[string]string{"CUSTOM_GPU_SETTING": "custom-value", constants.NvidiaVisibleDevices: "0"}
	directEnvVars := map[string]string{"CUSTOM_DIRECT_ENV": "direct-value", constants.NvidiaVisibleDevices: "0"}
	bindingState := &state.BindingState{
		BindingPodAnnotations: map[string]string{"binding-annotation": "value"},
		FractionalBindingData: &state.FractionalBindingData{
			ContainerRef:  &resources.PodContainerRef{Container: &pod.Spec.Containers[0]},
			EnvVars:       envVars,
			DirectEnvVars: directEnvVars,
		},
	}
	storage := fake.NewClientBuilder().WithObjects(pod).Build()
	binder := NewBinder(storage, storage, nil, nil)
	require.NoError(t, binder.applyBindingContext(t.Context(), pod, bindingState))

	capabilities := &v1.ConfigMap{}
	require.NoError(t, storage.Get(t.Context(), client.ObjectKey{Namespace: "ns", Name: "sharing-0"}, capabilities))
	require.Equal(t, envVars, capabilities.Data)
	directEnv := &v1.ConfigMap{}
	require.NoError(t, storage.Get(t.Context(), client.ObjectKey{Namespace: "ns", Name: "sharing-0-evar"}, directEnv))
	require.Equal(t, directEnvVars, directEnv.Data)
	require.Equal(t, "0", envVars[constants.NvidiaVisibleDevices])
	storedPod := &v1.Pod{}
	require.NoError(t, storage.Get(t.Context(), client.ObjectKeyFromObject(pod), storedPod))
	require.Equal(t, "value", storedPod.Annotations["binding-annotation"])
}
