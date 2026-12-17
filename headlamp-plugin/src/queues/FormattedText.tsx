// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

import Tooltip from '@mui/material/Tooltip';
import { Formatted } from './units';

// Exceptional values explain themselves in a tooltip that keyboard focus also opens. The tooltip
// describes the value; the visible value stays the accessible name.
export function FormattedText({ cell }: { cell: Formatted }) {
  if (!cell.title) return <>{cell.text}</>;
  return (
    <Tooltip describeChild title={cell.title}>
      {/* Focusable only so keyboard users can open the tooltip; it has no action. */}
      {/* eslint-disable-next-line jsx-a11y/no-noninteractive-tabindex */}
      <span tabIndex={0}>{cell.text}</span>
    </Tooltip>
  );
}
