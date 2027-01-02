/**
 * frontend/src/shared/components/tables/hooks/useGridTableRowRenderer.test.tsx
 *
 * Test suite for useGridTableRowRenderer.
 * Covers key behaviors and edge cases for useGridTableRowRenderer.
 */

import { useGridTableRowRenderer } from '@shared/components/tables/hooks/useGridTableRowRenderer';
import type React from 'react';
import { act } from 'react';
import * as ReactDOM from 'react-dom/client';
import { describe, expect, it, vi } from 'vitest';
import { requireValue } from '@/test-utils/requireValue';

type Row = { name: string };
type RowRendererOptions = Parameters<typeof useGridTableRowRenderer<Row>>[0];

const renderHook = <T,>(hook: () => T) => {
  const result: { current: T | undefined } = { current: undefined };

  const TestComponent: React.FC = () => {
    result.current = hook();
    return null;
  };

  const container = document.createElement('div');
  document.body.appendChild(container);
  const root = ReactDOM.createRoot(container);
  const body = document.createElement('tbody');
  const rows = ReactDOM.createRoot(body);

  act(() => {
    root.render(<TestComponent />);
  });

  return {
    get: () =>
      requireValue(result.current, 'expected test value in useGridTableRowRenderer.test.tsx'),
    rerender: () => act(() => root.render(<TestComponent />)),
    cells(row: React.ReactNode) {
      act(() => rows.render(row));
      return Array.from(body.querySelectorAll('td'));
    },
    cleanup: () => {
      act(() => {
        rows.unmount();
        root.unmount();
      });
      document.body.removeChild(container);
    },
  };
};

describe('useGridTableRowRenderer', () => {
  const baseColumns: RowRendererOptions['columnRenderModels'] = [
    {
      column: {
        key: 'name',
        header: 'Name',
        alignHeader: 'right',
        render: (row) => row.name,
      },
      key: 'name',
      className: 'name-col',
      cellStyle: { width: 100 },
      start: 0,
      end: 0,
      width: 100,
    },
    {
      column: {
        key: 'age',
        header: 'Age',
        alignData: 'center',
        render: (row) => row.name,
      },
      key: 'age',
      className: 'age-col',
      cellStyle: { width: 50 },
      start: 100,
      end: 150,
      width: 50,
    },
  ];

  it('reuses unchanged cells as focus moves, and routes a recycled row’s menu to the current object and index', () => {
    const first = { name: 'alpha' };
    const second = { name: 'beta' };
    const menu = vi.fn();
    const read = vi.fn((column, row: Row) => ({ content: row.name, text: column.key }));
    const options: RowRendererOptions = {
      keyExtractor: (row) => row.name,
      handleRowClick: vi.fn(),
      handleRowMouseEnter: vi.fn(),
      handleRowMouseLeave: vi.fn(),
      columnRenderModels: baseColumns,
      columnVirtualizationConfig: {
        enabled: false,
        overscanColumns: 0,
        stickyStart: 0,
        stickyEnd: 0,
      },
      columnWindowRange: { startIndex: 0, endIndex: 1 },
      handleContextMenu: menu,
      getCachedCellContent: read,
      measureRowRef: vi.fn(),
    };
    function Table({ row, index, focused }: { row: Row; index: number; focused?: boolean }) {
      const render = useGridTableRowRenderer({
        ...options,
        getRowClassName: () => (focused ? 'gridtable-row--focused' : ''),
      });
      return (
        <table>
          <tbody>{render(row, index, false, 'slot')}</tbody>
        </table>
      );
    }
    const container = document.createElement('div');
    const root = ReactDOM.createRoot(container);
    try {
      act(() => root.render(<Table row={first} index={0} />));
      read.mockClear();
      act(() => root.render(<Table row={first} index={0} focused />));
      expect(container.querySelector('tr')?.getAttribute('aria-selected')).toBe('true');
      expect(read).not.toHaveBeenCalled();
      act(() => root.render(<Table row={second} index={4} />));
      act(() => root.render(<Table row={second} index={5} />));
      const cell = requireValue(container.querySelector('td'), 'expected row menu target');
      expect(cell.textContent).toBe('beta');
      cell.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true }));
      expect(menu).toHaveBeenCalledWith(expect.anything(), 'name', second, 5);
    } finally {
      act(() => root.unmount());
    }
  });

  it('renders rows with virtualization applied', () => {
    const measureRowRef = vi.fn();
    const handleRowClick = vi.fn();
    const renderers = renderHook(() =>
      useGridTableRowRenderer({
        keyExtractor: (_item, index) => `row-${index}`,
        getRowClassName: () => 'custom-row',
        isRowSelected: () => true,
        getRowStyle: () => ({ color: 'red' }),
        handleRowClick,
        handleRowMouseEnter: vi.fn(),
        handleRowMouseLeave: vi.fn(),
        columnRenderModels: baseColumns,
        columnVirtualizationConfig: {
          enabled: true,
          overscanColumns: 0,
          stickyStart: 1,
          stickyEnd: 0,
        },
        columnWindowRange: { startIndex: 0, endIndex: 0 },
        handleContextMenu: vi.fn(),
        getCachedCellContent: (column, item) => ({
          content: `${column.key}-${item.name}`,
          text: item.name,
        }),
        measureRowRef,
      })
    );

    const renderRow = renderers.get();
    const rowElement = renderRow({ name: 'alpha' }, 0, true, 'row-alpha') as React.ReactElement;
    const rowProps = rowElement.props as {
      className: string;
      onClick: (event: React.MouseEvent<HTMLDivElement>) => void;
      [key: string]: unknown;
    };
    expect(rowProps.className).toContain('gridtable-row');
    expect(rowProps.className).toContain('custom-row');
    expect(rowProps['data-row-selected']).toBe('true');

    const fakeEvent = {
      stopPropagation: vi.fn(),
      target: document.createElement('div'),
    } as unknown as React.MouseEvent<HTMLDivElement>;
    rowProps.onClick(fakeEvent);
    expect(handleRowClick).toHaveBeenCalledOnce();
    expect(handleRowClick).toHaveBeenCalledWith({ name: 'alpha' }, 0, fakeEvent);

    const cells = renderers.cells(rowElement);
    expect(cells).toHaveLength(1); // virtualization trimmed non-sticky column

    expect(typeof rowProps.onClick).toBe('function');

    renderers.cleanup();
  });

  it('keeps sticky cells while updating the window and skips rendering excluded cells', () => {
    const models = ['name', 'first', 'second', 'last'].map((key) => ({
      ...baseColumns[0],
      key,
      column: { ...baseColumns[0].column, key },
    }));
    let range = { startIndex: 2, endIndex: 2 };
    const getCachedCellContent = vi.fn((column, item: Row) => ({
      content: `${column.key}-${item.name}`,
      text: item.name,
    }));
    const renderer = renderHook(() =>
      useGridTableRowRenderer({
        keyExtractor: (row: Row) => row.name,
        handleRowClick: vi.fn(),
        handleRowMouseEnter: vi.fn(),
        handleRowMouseLeave: vi.fn(),
        columnRenderModels: models,
        columnVirtualizationConfig: {
          enabled: true,
          overscanColumns: 0,
          stickyStart: 1,
          stickyEnd: 1,
        },
        columnWindowRange: range,
        handleContextMenu: vi.fn(),
        getCachedCellContent,
        measureRowRef: vi.fn(),
      })
    );
    try {
      renderer.cells(renderer.get()({ name: 'alpha' }, 0, false, 'alpha'));
      expect(getCachedCellContent.mock.calls.map(([column]) => column.key)).toEqual([
        'name',
        'second',
        'last',
      ]);
      getCachedCellContent.mockClear();
      range = { startIndex: 1, endIndex: 1 };
      renderer.rerender();
      renderer.cells(renderer.get()({ name: 'beta' }, 1, false, 'beta'));
      expect(getCachedCellContent.mock.calls.map(([column]) => column.key)).toEqual([
        'name',
        'first',
        'last',
      ]);
    } finally {
      renderer.cleanup();
    }
  });

  it('renders plain rows when virtualization disabled', () => {
    const measureRowRef = vi.fn();
    const handleRowClick = vi.fn();
    const renderers = renderHook(() =>
      useGridTableRowRenderer({
        keyExtractor: (_item, index) => `row-${index}`,
        getRowClassName: () => '',
        getRowStyle: undefined,
        handleRowClick,
        handleRowMouseEnter: vi.fn(),
        handleRowMouseLeave: vi.fn(),
        columnRenderModels: baseColumns,
        columnVirtualizationConfig: {
          enabled: false,
          overscanColumns: 0,
          stickyStart: 0,
          stickyEnd: 0,
        },
        columnWindowRange: { startIndex: 0, endIndex: 1 },
        handleContextMenu: vi.fn(),
        getCachedCellContent: () => ({ content: 'cell', text: 'cell' }),
        measureRowRef,
      })
    );

    const renderRow = renderers.get();
    const rowElement = renderRow(
      { name: 'beta' },
      1,
      false,
      'row-beta',
      'slot-1'
    ) as React.ReactElement;
    const rowProps = rowElement.props as {
      className: string;
      onClick: (event: React.MouseEvent<HTMLDivElement>) => void;
      'data-grid-slot'?: string;
    };
    expect(rowProps['data-grid-slot']).toBe('slot-1');
    expect(rowProps.className).toContain('gridtable-row');
    const cells = renderers.cells(rowElement);
    expect(cells).toHaveLength(2);
    expect(cells[0]?.dataset.align).toBe('left');
    expect(cells[1]?.dataset.align).toBe('center');
    const event = {
      stopPropagation: vi.fn(),
      target: document.createElement('div'),
    } as unknown as React.MouseEvent<HTMLDivElement>;
    rowProps.onClick(event);
    expect(handleRowClick).toHaveBeenCalledWith({ name: 'beta' }, 1, event);
    renderers.cleanup();
  });

  it('supports right-aligned data independently from header alignment', () => {
    const rightAlignedColumns: RowRendererOptions['columnRenderModels'] = [
      {
        ...baseColumns[0],
        column: {
          ...baseColumns[0].column,
          alignHeader: 'center',
          alignData: 'right',
        },
      },
    ];
    const renderers = renderHook(() =>
      useGridTableRowRenderer({
        keyExtractor: (_item, index) => `row-${index}`,
        getRowClassName: () => '',
        getRowStyle: undefined,
        handleRowClick: vi.fn(),
        handleRowMouseEnter: vi.fn(),
        handleRowMouseLeave: vi.fn(),
        columnRenderModels: rightAlignedColumns,
        columnVirtualizationConfig: {
          enabled: false,
          overscanColumns: 0,
          stickyStart: 0,
          stickyEnd: 0,
        },
        columnWindowRange: { startIndex: 0, endIndex: 0 },
        handleContextMenu: vi.fn(),
        getCachedCellContent: () => ({ content: 'cell', text: 'cell' }),
        measureRowRef: vi.fn(),
      })
    );

    const renderRow = renderers.get();
    const rowElement = renderRow({ name: 'gamma' }, 0, false, 'row-gamma') as React.ReactElement;
    expect(renderers.cells(rowElement)[0]?.dataset.align).toBe('right');

    renderers.cleanup();
  });

  it('does not assign native title tooltips to grid cells', () => {
    const renderers = renderHook(() =>
      useGridTableRowRenderer({
        keyExtractor: (_item, index) => `row-${index}`,
        getRowClassName: () => '',
        getRowStyle: undefined,
        handleRowClick: vi.fn(),
        handleRowMouseEnter: vi.fn(),
        handleRowMouseLeave: vi.fn(),
        columnRenderModels: baseColumns,
        columnVirtualizationConfig: {
          enabled: false,
          overscanColumns: 0,
          stickyStart: 0,
          stickyEnd: 0,
        },
        columnWindowRange: { startIndex: 0, endIndex: 1 },
        handleContextMenu: vi.fn(),
        getCachedCellContent: () => ({ content: 'cell', text: 'tooltip text' }),
        measureRowRef: vi.fn(),
      })
    );

    const renderRow = renderers.get();
    const rowElement = renderRow({ name: 'beta' }, 1, false, 'row-beta') as React.ReactElement;
    const cells = renderers.cells(rowElement);
    expect(cells[0]?.hasAttribute('title')).toBe(false);

    renderers.cleanup();
  });
});
