// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

import { K8s, Router } from '@kinvolk/headlamp-plugin/lib';
import {
  DetailsGrid,
  Link,
  NameValueTableRow,
  SectionBox,
} from '@kinvolk/headlamp-plugin/lib/CommonComponents';
import Table from '@mui/material/Table';
import TableBody from '@mui/material/TableBody';
import TableCell from '@mui/material/TableCell';
import TableContainer from '@mui/material/TableContainer';
import TableHead from '@mui/material/TableHead';
import TableRow from '@mui/material/TableRow';
import Typography from '@mui/material/Typography';
import { ReactNode, useMemo } from 'react';
import { useParams } from 'react-router-dom';
import { detailState } from './detail';
import { FormattedText } from './FormattedText';
import { KaiQueue, Queue } from './queue';
import { analyzeHierarchy, Hierarchy, warningText } from './tree';
import { formatCells, resourceRows } from './units';

type KubeObject = InstanceType<typeof K8s.cluster.KubeObject>;
type List = { items: KubeObject[] | null; errors: unknown[] | null; isFetching?: boolean };
type Tree = Hierarchy<KubeObject> | null;

const DISAGREE_TEXT =
  'Queue details and the queue list disagree. Refresh to confirm the current state.';

// DetailsGrid may hand over a generic custom resource; read it as a Queue either way.
const asQueue = (item: KubeObject) =>
  item instanceof Queue ? item : new Queue(item.jsonData as KaiQueue, item.cluster);

const queueLink = (name: string) => (
  <Link routeName="kai-queue-detail" params={{ name }}>
    {name}
  </Link>
);

const COLUMNS = ['Quota', 'Limit', 'Over-quota weight', 'Allocated', 'Allocated (non-preemptible)'];

function ResourcesTable({ queue }: { queue: Queue }) {
  return (
    <TableContainer>
      <Table size="small" sx={{ '& td, & th': { whiteSpace: 'nowrap' } }}>
        <TableHead>
          <TableRow>
            <TableCell>Resource</TableCell>
            {COLUMNS.map(c => (
              <TableCell key={c} align="right">
                {c}
              </TableCell>
            ))}
          </TableRow>
        </TableHead>
        <TableBody>
          {resourceRows(queue).map(r => {
            // One unit per row, so quota, limit and allocation compare at a glance.
            const [quota, limit, allocated, nonPreemptible] = formatCells(r.resource, [
              r.quota,
              r.limit,
              r.allocated,
              r.nonPreemptible,
            ]);
            const [weight] = formatCells('weight', [r.weight]);
            return (
              <TableRow key={r.resource}>
                <TableCell component="th" scope="row">
                  {r.label}
                </TableCell>
                {[quota, limit, weight, allocated, nonPreemptible].map((cell, i) => (
                  <TableCell key={COLUMNS[i]} align="right">
                    <FormattedText cell={cell} />
                  </TableCell>
                ))}
              </TableRow>
            );
          })}
        </TableBody>
      </Table>
    </TableContainer>
  );
}

const RELATION_TEXT = {
  'list-loading': 'Loading',
  'list-unavailable': 'Unavailable',
  updating: 'Updating',
};

export function queueInfo(list: List, tree?: Tree) {
  return (item: KubeObject | null): NameValueTableRow[] => {
    if (!item) return [];
    const queue = asQueue(item);
    const rows: NameValueTableRow[] = [{ name: 'Priority', value: queue.priority }];
    const state = detailState(queue, list, tree);
    switch (state.kind) {
      case 'list-loading':
      case 'list-unavailable':
      case 'updating': {
        const text = RELATION_TEXT[state.kind];
        return [...rows, { name: 'Parent', value: text }, { name: 'Children', value: text }];
      }
      case 'mismatch':
        return [...rows, { name: 'Status', value: state.refreshing ? 'Updating' : DISAGREE_TEXT }];
      case 'ok': {
        const { parent, children } = state;
        return [
          ...rows,
          {
            name: 'Parent',
            value: !parent ? (
              '-'
            ) : (
              <>
                {/* A missing parent has no page to link to. */}
                {parent.warning?.kind === 'missing-parent' ? parent.name : queueLink(parent.name)}
                {parent.warning && (
                  <Typography component="div" variant="caption" color="warning.main">
                    {warningText(parent.warning)}
                  </Typography>
                )}
              </>
            ),
          },
          {
            name: 'Children',
            value: children.length
              ? children.map((c, i) => (
                  <span key={c}>
                    {i > 0 && ', '}
                    {queueLink(c)}
                  </span>
                ))
              : '-',
          },
        ];
      }
    }
  };
}

export function queueSections(list: List, tree?: Tree) {
  return (item: KubeObject | null): ReactNode[] => {
    if (!item) return [];
    const queue = asQueue(item);
    const state = detailState(queue, list, tree);
    // Allocation is hidden while the LIST holds another object: the GET may be the stale one.
    const body =
      state.kind === 'mismatch' ? (
        <Typography>{state.refreshing ? 'Updating' : DISAGREE_TEXT}</Typography>
      ) : (
        <ResourcesTable queue={queue} />
      );
    return [
      <SectionBox key="resources" title="Resources">
        {body}
      </SectionBox>,
    ];
  };
}

export function QueueDetail() {
  const { name } = useParams<{ name: string }>();
  const cluster = K8s.useCluster() ?? undefined;
  const list = Queue.useList({ cluster });
  const tree = useMemo(() => list.items && analyzeHierarchy(list.items), [list.items]);
  return (
    <DetailsGrid
      key={name}
      resourceType={Queue}
      name={name}
      noDefaultActions
      backLink={Router.createRouteURL('kai-queues')}
      extraInfo={queueInfo(list, tree)}
      extraSections={queueSections(list, tree)}
    />
  );
}
