# What Is KAI Scheduler

> [!NOTE]
> Outline. This page is not written yet. The sections list what it will cover, and the Sources section lists the existing pages the content comes from.

A short introduction for someone who is deciding whether KAI Scheduler fits their cluster.

## What KAI Scheduler is

- A Kubernetes scheduler that optimizes GPU resource allocation for AI and machine learning workloads.
- Built to manage large-scale GPU clusters, including thousands of nodes, and a high throughput of workloads.
- Supports the whole AI lifecycle, from small interactive jobs to large training and inference, in the same cluster.

## What it does for administrators and users

- Administrators allocate GPU resources to workloads dynamically.
- It keeps resources fair between the different consumers, such as teams.

## How it fits with other schedulers

- It can run alongside other schedulers installed on the cluster.
- It is built on kube-batch.

## When to use KAI Scheduler

- Fit: the situations where KAI Scheduler is a good choice. TBD: engineering input.

## What KAI Scheduler is not

- The boundaries of the project. TBD: engineering input.

## Where to go next

- Key Features, to see what KAI Scheduler can do.
- Architecture Overview, to see how it works.
- Prerequisites and Installation, to install it, and the Quickstart to run a first workload.

## Sources

- [README](../../README.md) introduction

## Open

- When to use and what it is not: the README does not cover these. Needs engineering.

