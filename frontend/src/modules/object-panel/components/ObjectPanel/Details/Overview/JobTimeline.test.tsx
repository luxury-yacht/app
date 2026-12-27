/**
 * frontend/src/modules/object-panel/components/ObjectPanel/Details/Overview/JobTimeline.test.tsx
 */

import type React from 'react';
import { act } from 'react';
import * as ReactDOM from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { requireValue } from '@/test-utils/requireValue';
import { JobTimeline } from './JobTimeline';

describe('JobTimeline', () => {
  let container: HTMLDivElement;
  let root: ReactDOM.Root;

  const renderTimeline = async (props: React.ComponentProps<typeof JobTimeline>) => {
    await act(async () => {
      root.render(<JobTimeline {...props} />);
      await Promise.resolve();
    });
  };

  beforeEach(() => {
    // Pin "now" so window math is deterministic.
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2024-06-15T12:00:00Z'));
    container = document.createElement('div');
    document.body.appendChild(container);
    root = ReactDOM.createRoot(container);
  });

  afterEach(() => {
    act(() => root.unmount());
    container.remove();
    vi.useRealTimers();
  });

  it('renders a bar per in-window run, colored by status', async () => {
    await renderTimeline({
      jobs: [
        {
          name: 'job-success',
          status: 'Complete',
          startTime: '2024-06-15T11:00:00Z',
          durationSeconds: 60,
        },
        {
          name: 'job-failed',
          status: 'Failed',
          startTime: '2024-06-15T10:00:00Z',
          durationSeconds: 30,
        },
        {
          name: 'job-too-old',
          status: 'Complete',
          // 3 days old → outside default 24h window.
          startTime: '2024-06-12T10:00:00Z',
          durationSeconds: 60,
        },
      ],
    });

    const bars = container.querySelectorAll('.job-timeline-bar');
    // Two of three are inside the 24h window.
    expect(bars).toHaveLength(2);
    expect(container.querySelector('.job-timeline-bar--healthy')).toBeTruthy();
    expect(container.querySelector('.job-timeline-bar--unhealthy')).toBeTruthy();
  });

  it('colors a run whose outcome is decided while its pods still stop', async () => {
    const startTime = '2024-06-15T11:00:00Z';
    await renderTimeline({
      jobs: [
        { name: 'job-completing', status: 'Completing', startTime, durationSeconds: 60 },
        { name: 'job-failing', status: 'Failing', startTime, durationSeconds: 60 },
      ],
    });

    expect(container.querySelectorAll('.job-timeline-bar--healthy')).toHaveLength(1);
    expect(container.querySelectorAll('.job-timeline-bar--unhealthy')).toHaveLength(1);
  });

  it('shows empty-state copy when no runs fall within the window', async () => {
    await renderTimeline({
      jobs: [
        {
          name: 'too-old',
          status: 'Complete',
          startTime: '2024-06-10T00:00:00Z',
          durationSeconds: 10,
        },
      ],
    });

    expect(container.textContent).toContain('No runs in last');
  });

  it('keeps active runs visible even when their snapshot duration ended before the window', async () => {
    await renderTimeline({
      jobs: [
        {
          name: 'old-completed',
          status: 'Complete',
          startTime: '2024-06-15T08:00:00Z',
          durationSeconds: 60,
        },
        {
          name: 'old-running',
          status: 'Running',
          startTime: '2024-06-15T08:00:00Z',
          durationSeconds: 60,
        },
        {
          name: 'old-active',
          status: 'Active',
          startTime: '2024-06-15T08:30:00Z',
          durationSeconds: 30,
        },
      ],
    });

    const bars = container.querySelectorAll('.job-timeline-bar');
    expect(bars).toHaveLength(2);
    expect(container.querySelectorAll('.job-timeline-bar--running')).toHaveLength(2);
  });

  it('invokes onJobClick with the job name when a bar is clicked', async () => {
    const onJobClick = vi.fn();
    await renderTimeline({
      onJobClick,
      jobs: [
        {
          name: 'job-a',
          status: 'Complete',
          startTime: '2024-06-15T11:00:00Z',
          durationSeconds: 60,
        },
      ],
    });

    const bar = container.querySelector<HTMLButtonElement>('.job-timeline-bar--clickable');
    expect(bar).toBeTruthy();
    await act(async () => {
      requireValue(bar, 'expected test value in JobTimeline.test.tsx').click();
    });
    expect(onJobClick).toHaveBeenCalledWith('job-a');
  });

  it('stacks overlapping runs and reuses the first available row in start-time order', async () => {
    await renderTimeline({
      onJobClick: vi.fn(),
      jobs: [
        { name: 'later', startTime: '2024-06-15T11:00:00Z', durationSeconds: 600 },
        { name: 'long', startTime: '2024-06-15T09:30:00Z', durationSeconds: 7200 },
        { name: 'short', startTime: '2024-06-15T10:00:00Z', durationSeconds: 600 },
      ],
    });

    const bars = Array.from(container.querySelectorAll<HTMLButtonElement>('.job-timeline-bar'));
    expect(bars.map((bar) => bar.getAttribute('aria-label'))).toEqual([
      'Open job long',
      'Open job short',
      'Open job later',
    ]);
    expect(bars.map((bar) => bar.style.top)).toEqual(['0px', '14px', '14px']);
  });

  it('switches window via the chip buttons and re-filters', async () => {
    await renderTimeline({
      jobs: [
        {
          name: 'four-hours-ago',
          status: 'Complete',
          // Outside the default 3h window, inside 12h.
          startTime: '2024-06-15T08:00:00Z',
          durationSeconds: 60,
        },
      ],
    });

    // Default 3h: hidden.
    expect(container.querySelectorAll('.job-timeline-bar')).toHaveLength(0);
    expect(container.textContent).toContain('No runs in last 3h');

    // Switch to 12h — should appear.
    const twelveHourBtn = Array.from(
      container.querySelectorAll<HTMLButtonElement>('.job-timeline-window')
    ).find((b) => b.textContent === '12h');
    expect(twelveHourBtn).toBeTruthy();
    await act(async () => {
      requireValue(twelveHourBtn, 'expected test value in JobTimeline.test.tsx').click();
    });
    expect(container.querySelectorAll('.job-timeline-bar')).toHaveLength(1);
  });
});
