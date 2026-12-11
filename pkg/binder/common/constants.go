// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package common

const (
	GPUPortion            = "GPU_PORTION"
	NumOfGpusEnvVarBC     = "RUNAI_NUM_OF_GPUS" // Deprecated, please use GPU_PORTION env var instead
	CudaDeviceMemoryLimit   = "CUDA_DEVICE_MEMORY_LIMIT"
	NvidiaGPUMemoryRequest  = "NVIDIA_GPU_MEMORY_REQUEST"
	NvidiaGPUMemoryLimit    = "NVIDIA_GPU_MEMORY_LIMIT"
	LDPreload               = "LD_PRELOAD"
	ReceivedTypeFraction  = "Fraction"
	ReceivedTypeRegular   = "Regular"
)
