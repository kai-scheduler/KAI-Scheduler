// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

import { K8s } from '@kinvolk/headlamp-plugin/lib';
import {
  EmptyContent,
  Link,
  Loader,
  SectionBox,
} from '@kinvolk/headlamp-plugin/lib/CommonComponents';
import Box from '@mui/material/Box';
import Table from '@mui/material/Table';
import TableBody from '@mui/material/TableBody';
import TableCell from '@mui/material/TableCell';
import TableContainer from '@mui/material/TableContainer';
import TableHead from '@mui/material/TableHead';
import TableRow from '@mui/material/TableRow';
import Typography from '@mui/material/Typography';
import { useMemo } from 'react';
import { FormattedText } from './FormattedText';
import { Queue } from './queue';
import { analyzeHierarchy, preorderRows, warningText } from './tree';
import { formatCells, Formatted, resourceRows } from './units';

const COLUMNS = ['GPU (alloc / quota)', 'CPU cores (alloc / quota)', 'Memory (alloc / quota)'];
// Screen-reader-only text; same rules as MUI's visuallyHidden.
const visuallyHidden = {
  border: 0,
  clip: 'rect(0 0 0 0)',
  height: '1px',
  margin: '-1px',
  overflow: 'hidden',
  padding: 0,
  position: 'absolute',
  whiteSpace: 'nowrap',
  width: '1px',
} as const;
// Deeper levels stop indenting so long chains keep the name readable.
const MAX_INDENT = 8;

function pair(cells: Formatted[]) {
  const [alloc, quota] = cells;
  return (
    <>
      <FormattedText cell={alloc} />
      {' / '}
      <FormattedText cell={quota} />
    </>
  );
}

export function QueueList() {
  const cluster = K8s.useCluster() ?? undefined;
  const { items, errors } = Queue.useList({ cluster });
  const rows = useMemo(() => preorderRows(analyzeHierarchy(items ?? [])), [items]);
  const errorText = errors?.length
    ? errors.map(e => e.message?.trim() || 'Failed to load queues').join('; ')
    : '';

  let body;
  if (errorText && !items?.length) {
    body = <EmptyContent color="error">{errorText}</EmptyContent>;
  } else if (items === null) {
    body = <Loader title="Loading queues" />;
  } else if (items.length === 0) {
    body = <EmptyContent>No queues in this cluster</EmptyContent>;
  } else {
    body = (
      <>
        {errorText && (
          <Typography color="warning.main" variant="body2">
            {`Showing last loaded data: ${errorText}`}
          </Typography>
        )}
        <TableContainer>
          <Table size="small" sx={{ '& td, & th': { whiteSpace: 'nowrap' } }}>
            <TableHead>
              <TableRow>
                <TableCell>Name</TableCell>
                <TableCell align="right">Priority</TableCell>
                {COLUMNS.map(c => (
                  <TableCell key={c} align="right">
                    {c}
                  </TableCell>
                ))}
              </TableRow>
            </TableHead>
            <TableBody>
              {rows.map(({ queue, depth, warning }) => (
                <TableRow key={queue.metadata.uid ?? queue.metadata.name}>
                  <TableCell component="th" scope="row">
                    <Box pl={Math.min(depth, MAX_INDENT) * 2}>
                      <Link routeName="kai-queue-detail" params={{ name: queue.metadata.name }}>
                        {queue.metadata.name}
                      </Link>
                      {depth > 0 && <span style={visuallyHidden}>{`level ${depth + 1}`}</span>}
                      {warning && (
                        <Typography component="div" variant="caption" color="warning.main">
                          {warningText(warning)}
                        </Typography>
                      )}
                    </Box>
                  </TableCell>
                  <TableCell align="right">{queue.priority}</TableCell>
                  {resourceRows(queue).map(r => (
                    <TableCell key={r.resource} align="right">
                      {pair(formatCells(r.resource, [r.allocated, r.quota]))}
                    </TableCell>
                  ))}
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </TableContainer>
      </>
    );
  }
  return <SectionBox title="Queues">{body}</SectionBox>;
}
