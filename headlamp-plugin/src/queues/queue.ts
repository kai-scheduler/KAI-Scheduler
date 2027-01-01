// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

import { K8s } from '@kinvolk/headlamp-plugin/lib';
import { QueueSpec, QueueStatus } from './units';

export interface KaiQueue extends K8s.cluster.KubeObjectInterface {
  spec?: QueueSpec;
  status?: QueueStatus;
}

// Imported through the K8s namespace: the build maps it to pluginLib.K8s and tests resolve it
// without a path alias, which a lib/k8s/cluster subpath import does not.

// Scheduler default when spec.priority is unset.
export const DEFAULT_PRIORITY = 100;

export class Queue extends K8s.cluster.KubeObject<KaiQueue> {
  static kind = 'Queue';
  static apiName = 'queues';
  static apiVersion = 'scheduling.run.ai/v2';
  static isNamespaced = false;

  static get listRoute() {
    return 'kai-queues';
  }

  static get detailsRoute() {
    return 'kai-queue-detail';
  }

  get spec(): QueueSpec {
    return this.jsonData.spec ?? {};
  }

  // May be undefined: an absent status is shown as unknown, not as zero.
  get status(): QueueStatus | undefined {
    return this.jsonData.status;
  }

  get priority(): number {
    return this.spec.priority ?? DEFAULT_PRIORITY;
  }
}
