// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

// Test helpers shared by the queue render tests.

import { theme } from '@kinvolk/headlamp-plugin/lib/components/TestHelpers/theme';
import { ThemeProvider } from '@mui/material/styles';
import { render, screen, within } from '@testing-library/react';
import { ReactElement, ReactNode } from 'react';

// SectionBox reads Headlamp's theme extensions and crashes under the default MUI theme.
// The theme is a wrapper so it survives rerender().
const Themed = ({ children }: { children: ReactNode }) => (
  <ThemeProvider theme={theme}>{children}</ThemeProvider>
);
export const renderWithTheme = (ui: ReactElement) => render(ui, { wrapper: Themed });

// Text of the cell in the table row that holds `rowText`, under the column header `column`.
export function cellText(rowText: string, column: string): string {
  const row = screen.getByText(rowText, { selector: 'a, th, td' }).closest('tr')!;
  const table = row.closest('table')!;
  const headers = within(table)
    .getAllByRole('columnheader')
    .map(h => h.textContent);
  const index = headers.indexOf(column);
  if (index < 0) throw new Error(`no column ${column} in ${headers.join(', ')}`);
  return row.querySelectorAll('th, td')[index].textContent ?? '';
}

type QueueJson = {
  kind: string;
  apiVersion: string;
  metadata: { name: string; uid: string; creationTimestamp: string };
  spec: Record<string, unknown>;
  status?: Record<string, unknown>;
};

// A Queue object as the API server returns it.
export function queueJson(
  name: string,
  spec: Record<string, unknown> = {},
  status?: Record<string, unknown>,
  uid = `uid-${name}`
): QueueJson {
  return {
    kind: 'Queue',
    apiVersion: 'scheduling.run.ai/v2',
    metadata: { name, uid, creationTimestamp: '2026-01-01T00:00:00Z' },
    spec,
    ...(status ? { status } : {}),
  };
}

// Distinct values in every cell, so a swapped column or field shows up.
export const distinctQueue = () =>
  queueJson(
    'distinct',
    {
      priority: 0,
      resources: {
        gpu: { quota: 4, overQuotaWeight: 0.75 },
        cpu: { quota: 2000, limit: -1 },
        memory: { quota: 8000, limit: 0 },
      },
    },
    {
      allocated: { 'nvidia.com/gpu': '1500m', cpu: '1500m', memory: '4Gi' },
      allocatedNonPreemptible: { 'nvidia.com/gpu': '500m' },
    }
  );
