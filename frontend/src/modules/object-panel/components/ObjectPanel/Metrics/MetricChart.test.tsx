/**
 * frontend/src/modules/object-panel/components/ObjectPanel/Metrics/MetricChart.test.tsx
 */

import { act } from 'react';
import * as ReactDOM from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { installWindowProperty } from '@/test-utils/windowProperty';
import { MetricChart } from './MetricChart';
import type { MetricGraph, MetricSeriesRole } from './metricsTabModel';

// jsdom has no layout. Recharts measures a chart only when ResizeObserver exists,
// and reads the size from the chart container's clientWidth and clientHeight.
class NoopResizeObserver implements ResizeObserver {
  observe() {
    return undefined;
  }
  unobserve() {
    return undefined;
  }
  disconnect() {
    return undefined;
  }
}

const CHART_SIZE = { clientWidth: 400, clientHeight: 176 } as const;
type SizeKey = keyof typeof CHART_SIZE;
const SIZE_KEYS: SizeKey[] = ['clientWidth', 'clientHeight'];

const installChartSize = (): (() => void) => {
  const originals = {
    clientWidth: Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'clientWidth'),
    clientHeight: Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'clientHeight'),
  };
  for (const key of SIZE_KEYS) {
    Object.defineProperty(HTMLElement.prototype, key, {
      configurable: true,
      get(this: HTMLElement) {
        if (this.classList.contains('recharts-responsive-container')) {
          return CHART_SIZE[key];
        }
        return originals[key]?.get?.call(this) ?? 0;
      },
    });
  }
  return () => {
    for (const key of SIZE_KEYS) {
      const original = originals[key];
      if (original) {
        Object.defineProperty(HTMLElement.prototype, key, original);
      } else {
        Reflect.deleteProperty(HTMLElement.prototype, key);
      }
    }
  };
};

const TIMES = [0, 1, 2, 3].map((index) => 1_790_891_640_000 + index * 15_000);

const cpu = (roles: MetricSeriesRole[]): MetricGraph => ({
  id: 'cpu',
  title: 'CPU',
  unit: 'millicores',
  hasData: true,
  series: roles.map((role) => ({ role, values: [10, null, 30, 25] })),
});

describe('MetricChart', () => {
  let container: HTMLDivElement;
  let root: ReactDOM.Root;
  let restoreResizeObserver: () => void;
  let restoreChartSize: () => void;

  beforeEach(() => {
    restoreResizeObserver = installWindowProperty('ResizeObserver', NoopResizeObserver);
    restoreChartSize = installChartSize();
    container = document.createElement('div');
    document.body.appendChild(container);
    root = ReactDOM.createRoot(container);
  });

  afterEach(() => {
    act(() => root.unmount());
    container.remove();
    restoreChartSize();
    restoreResizeObserver();
  });

  const seriesFor = async (graph: MetricGraph) => {
    await act(async () => {
      root.render(<MetricChart graph={graph} times={TIMES} syncId="panel-1" />);
    });
    return {
      // Usage is a line with the area under it filled; the reservations are lines.
      filledAreas: container.querySelectorAll('.recharts-area-area').length,
      lines: container.querySelectorAll('.recharts-line').length,
    };
  };

  it('draws exactly the series the source returned, with usage filled', async () => {
    expect(await seriesFor(cpu(['usage', 'request', 'limit']))).toEqual({
      filledAreas: 1,
      lines: 2,
    });
    // A node also has an allocatable ceiling.
    expect(await seriesFor(cpu(['usage', 'request', 'limit', 'allocatable']))).toEqual({
      filledAreas: 1,
      lines: 3,
    });
    // No limit set: no limit line, rather than a line at zero.
    expect(await seriesFor(cpu(['usage']))).toEqual({ filledAreas: 1, lines: 0 });
  });
});
