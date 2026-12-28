import { ZoomProvider } from '@core/contexts/ZoomContext';
import { getTabbableElements } from '@shared/components/modals/getTabbableElements';
import { AppRegionNavigation } from '@ui/layout/AppRegionNavigation';
import { KeyboardProvider } from '@ui/shortcuts';
import { act, useState } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { PanelLayoutTestProvider } from '@/test-utils/PanelLayoutTestProvider';
import { requireValue } from '@/test-utils/requireValue';
import { createKindColumn, createResourceNameColumn, createTextColumn } from './columnFactories';
import GridTable from './GridTable';

// Keep table rendering, focus state, shortcut registration, and dispatch real.
// Only desktop integration is replaced in this DOM regression suite.
vi.mock('@core/desktop-runtime', () => ({
  desktopRuntimeAvailable: () => false,
  onEvent: () => () => undefined,
}));

const rows = [{ id: 'cluster-a|one', name: 'One' }];
const columns = [{ key: 'name', header: 'Name', render: (row: (typeof rows)[number]) => row.name }];

// A view's controlled row selection, owned the way Workloads and Nodes own it:
// a pointer click selects, Space opens or closes the row's detail and selects
// it, and the clear callback is offered only while a row is selected.
const selectionRows = ['a', 'b', 'c'].map((id) => ({ id: `cluster-a|${id}`, name: id }));
function SelectableTable() {
  const [selected, setSelected] = useState<string | null>(null);
  const [open, setOpen] = useState<string[]>([]);
  return (
    <GridTable
      data={selectionRows}
      columns={columns}
      keyExtractor={(item) => item.id}
      onRowPointerClick={(item) => setSelected(item.id)}
      onRowSelectionClear={selected ? () => setSelected(null) : undefined}
      isRowSelected={(item) => item.id === selected}
      onRowExpandToggle={(item) => {
        setSelected(item.id);
        setOpen((current) =>
          current.includes(item.id)
            ? current.filter((key) => key !== item.id)
            : [...current, item.id]
        );
      }}
      rowDetail={{
        openRowKeys: open,
        render: () => <span>detail</span>,
        getLabel: (item) => `Detail for ${item.name}`,
      }}
    />
  );
}

describe('GridTable keyboard integration', () => {
  let container: HTMLDivElement;
  let root: Root;

  beforeEach(() => {
    container = document.createElement('div');
    document.body.appendChild(container);
    root = createRoot(container);
  });

  afterEach(() => {
    act(() => root.unmount());
    container.remove();
  });

  it.each([false, true])(
    'skips duplicate object links but keeps independent row controls (virtualized: %s)',
    async (virtualized) => {
      const openObject = vi.fn();
      const openRelated = vi.fn();
      const data = [...rows, { id: 'cluster-a|two', name: 'Two' }];
      const resourceColumns = [
        createKindColumn<(typeof rows)[number]>({
          key: 'resource-type',
          getKind: () => 'Pod',
          onClick: openObject,
          // A badge that does not allow the row click still opens the object by itself.
          allowRowClick: false,
        }),
        {
          ...createResourceNameColumn<(typeof rows)[number]>({ onClick: openObject }),
          key: 'resource-name',
        },
        createKindColumn<(typeof rows)[number]>({
          key: 'related-kind',
          getKind: () => 'Namespace',
          onClick: openRelated,
          allowRowClick: false,
          rowAction: false,
        }),
        createTextColumn<(typeof rows)[number]>('owner', 'Owner', (row) => `${row.name} owner`, {
          onClick: openRelated,
          allowRowClick: false,
        }),
      ];
      const render = async (hasRowAction: boolean, kindColumn = resourceColumns[0]) =>
        act(async () => {
          root.render(
            <PanelLayoutTestProvider>
              <KeyboardProvider>
                <ZoomProvider>
                  <AppRegionNavigation />
                  <main data-app-region="content">
                    <GridTable
                      data={data}
                      columns={[kindColumn, ...resourceColumns.slice(1)]}
                      keyExtractor={(item) => item.id}
                      onRowClick={hasRowAction ? openObject : undefined}
                      virtualization={{ enabled: virtualized, threshold: 1 }}
                    />
                    <button type="button">After table</button>
                  </main>
                </ZoomProvider>
              </KeyboardProvider>
            </PanelLayoutTestProvider>
          );
        });
      const press = async (key: string, shiftKey = false) =>
        act(async () => {
          document.activeElement?.dispatchEvent(
            new KeyboardEvent('keydown', { key, shiftKey, bubbles: true, cancelable: true })
          );
        });

      await render(true);
      const table = requireValue(
        container.querySelector<HTMLElement>('table[tabindex="0"]'),
        'table'
      );
      await act(async () => table.focus());
      const firstRow = requireValue(container.querySelector<HTMLElement>('.gridtable-row'), 'row');
      expect(firstRow.style.position).toBe(virtualized ? 'absolute' : '');
      const kind = requireValue(
        firstRow.querySelector<HTMLButtonElement>('[data-column="resource-type"] button'),
        'Kind'
      );
      const name = requireValue(
        firstRow.querySelector<HTMLButtonElement>('[data-column="resource-name"] button'),
        'Name'
      );
      expect(kind.tabIndex).toBe(-1);
      expect(name.tabIndex).toBe(-1);

      await press('Tab');
      expect(document.activeElement?.textContent).toBe('Namespace');
      await press('Tab');
      expect(document.activeElement?.textContent).toBe('One owner');
      await press('Tab');
      expect(document.activeElement?.textContent).toBe('After table');
      await press('Tab', true);
      expect(document.activeElement?.textContent).toBe('One owner');
      await press('Tab', true);
      expect(document.activeElement?.textContent).toBe('Namespace');
      await press('Tab', true);
      expect(document.activeElement).toBe(table);
      await press('Enter');
      expect(openObject).toHaveBeenLastCalledWith(data[0]);
      await press('ArrowDown');
      await press('Enter');
      expect(openObject).toHaveBeenLastCalledWith(data[1]);
      expect(openObject).toHaveBeenCalledTimes(2);
      await press('Tab');
      await press('Tab');
      expect(document.activeElement?.textContent).toBe('Two owner');

      // Pointer access remains available on a link that no longer has its own Tab stop.
      await act(async () => {
        kind.dispatchEvent(new MouseEvent('click', { bubbles: true, detail: 1 }));
        name.dispatchEvent(new MouseEvent('click', { bubbles: true, detail: 1 }));
      });
      expect(openObject).toHaveBeenCalledTimes(4);
      expect(openObject).toHaveBeenLastCalledWith(data[0]);
      expect(openRelated).not.toHaveBeenCalled();

      await render(false);
      expect(kind.tabIndex).toBe(0);
      expect(name.tabIndex).toBe(0);
      await act(async () => table.focus());
      await press('Tab');
      expect(document.activeElement).toBe(kind);
      await press('Tab');
      expect(document.activeElement).toBe(name);
      await render(true);
      expect(kind.tabIndex).toBe(-1);
      expect(name.tabIndex).toBe(-1);
      await render(true, { ...resourceColumns[0], rowAction: false });
      expect(kind.tabIndex).toBe(0);
      expect(name.tabIndex).toBe(-1);
    }
  );

  it('tabs through only the current row controls and returns to row navigation', async () => {
    const onRowClick = vi.fn();
    const action = vi.fn();
    const data = [...rows, { id: 'cluster-a|two', name: 'Two' }];
    await act(async () =>
      root.render(
        <PanelLayoutTestProvider>
          <KeyboardProvider>
            <ZoomProvider>
              <AppRegionNavigation />
              <main data-app-region="content">
                <GridTable
                  data={data}
                  keyExtractor={(item) => item.id}
                  onRowClick={onRowClick}
                  virtualization={{ enabled: false }}
                  columns={[
                    ...columns,
                    {
                      key: 'actions',
                      header: 'Actions',
                      render: (row) => (
                        <>
                          <button type="button" onClick={action}>
                            {row.name} action
                          </button>
                          <button type="button" disabled>
                            Unavailable
                          </button>
                          <a href="#details">{row.name} details</a>
                        </>
                      ),
                    },
                  ]}
                />
                <button type="button">After table</button>
              </main>
            </ZoomProvider>
          </KeyboardProvider>
        </PanelLayoutTestProvider>
      )
    );
    const table = requireValue(
      container.querySelector<HTMLElement>('table[tabindex="0"]'),
      'table'
    );
    const press = async (key: string, shiftKey = false) => {
      await act(async () =>
        document.activeElement?.dispatchEvent(
          new KeyboardEvent('keydown', {
            key,
            shiftKey,
            bubbles: true,
            cancelable: true,
          })
        )
      );
    };
    await act(async () => table.focus());
    await press('Tab');
    expect(document.activeElement?.textContent).toBe('One action');
    await act(async () => (document.activeElement as HTMLElement).click());
    expect(action).toHaveBeenCalledOnce();
    expect(onRowClick).not.toHaveBeenCalled();
    await press('Tab');
    expect(document.activeElement?.textContent).toBe('One details');
    await press('Tab');
    expect(document.activeElement?.textContent).toBe('After table');
    await press('Tab', true);
    expect(document.activeElement?.textContent).toBe('One details');
    await press('Escape');
    expect(document.activeElement).toBe(table);
    await press('ArrowDown');
    await press('Tab');
    expect(document.activeElement?.textContent).toBe('Two action');
    await press('Tab', true);
    expect(document.activeElement).toBe(table);
    await press('Enter');
    expect(onRowClick).toHaveBeenCalledWith({ id: 'cluster-a|two', name: 'Two' });
    expect(getTabbableElements(container).some((el) => el.textContent === 'One action')).toBe(
      false
    );
  });

  it.each([false, true])(
    'keeps explicitly excluded metadata out of row Tab stops (virtualized: %s)',
    async (virtualized) => {
      const filterLogs = vi.fn();
      await act(async () =>
        root.render(
          <PanelLayoutTestProvider>
            <KeyboardProvider>
              <ZoomProvider>
                <AppRegionNavigation />
                <main data-app-region="content">
                  <GridTable
                    data={[...rows, { id: 'cluster-a|two', name: 'Two' }]}
                    columns={[
                      ...columns,
                      {
                        key: 'metadata',
                        header: 'Pod',
                        render: (row) => (
                          <button
                            type="button"
                            tabIndex={-1}
                            data-focus-trap-ignore="true"
                            onClick={() => filterLogs(row.name)}
                          >
                            {row.name} pod
                          </button>
                        ),
                      },
                    ]}
                    keyExtractor={(row) => row.id}
                    virtualization={{ enabled: virtualized, threshold: 1 }}
                  />
                  <button type="button">After logs</button>
                </main>
              </ZoomProvider>
            </KeyboardProvider>
          </PanelLayoutTestProvider>
        )
      );
      const table = requireValue(
        container.querySelector<HTMLElement>('table[tabindex="0"]'),
        'table'
      );
      const metadata = requireValue(
        container.querySelector<HTMLButtonElement>('[data-focus-trap-ignore]'),
        'metadata'
      );
      const press = async (key: string, shiftKey = false) =>
        act(async () => {
          document.activeElement?.dispatchEvent(
            new KeyboardEvent('keydown', { key, shiftKey, bubbles: true, cancelable: true })
          );
        });
      await act(async () => table.focus());
      expect(metadata.tabIndex).toBe(-1);
      await press('Tab');
      expect(document.activeElement?.textContent).toBe('After logs');
      await press('Tab', true);
      expect(document.activeElement).toBe(table);
      await press('ArrowDown');
      for (const control of container.querySelectorAll<HTMLButtonElement>(
        '[data-focus-trap-ignore]'
      )) {
        expect(control.tabIndex).toBe(-1);
      }
      await press('Tab');
      expect(document.activeElement?.textContent).toBe('After logs');
      await act(async () => metadata.click());
      expect(filterLogs).toHaveBeenCalledWith('One');

      await act(async () => table.focus());
      await press('Home');
      await act(async () => metadata.removeAttribute('data-focus-trap-ignore'));
      expect(metadata.tabIndex).toBe(0);
      await act(async () => metadata.setAttribute('data-focus-trap-ignore', 'true'));
      expect(metadata.tabIndex).toBe(-1);
    }
  );

  it.each(['Enter', ' '])(
    'does not activate a table row when %s belongs to its child button',
    async (key) => {
      const onRowClick = vi.fn();
      await act(async () =>
        root.render(
          <PanelLayoutTestProvider>
            <KeyboardProvider>
              <ZoomProvider>
                <GridTable
                  data={rows}
                  columns={[
                    {
                      key: 'action',
                      header: 'Action',
                      render: () => (
                        <button type="button" aria-label="Row action">
                          Action
                        </button>
                      ),
                    },
                  ]}
                  keyExtractor={(item) => item.id}
                  onRowClick={onRowClick}
                />
              </ZoomProvider>
            </KeyboardProvider>
          </PanelLayoutTestProvider>
        )
      );
      const button = requireValue(
        container.querySelector<HTMLElement>('[aria-label="Row action"]'),
        'row action'
      );
      await act(async () => button.focus());
      const event = new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true });
      await act(async () => {
        button.dispatchEvent(event);
      });
      expect(event.defaultPrevented).toBe(false);
      expect(onRowClick).not.toHaveBeenCalled();
    }
  );

  // A row's links open other objects than the row does: a Pod's Owner, its Node.
  // The keyboard reaches each link and the row separately, so Enter opens one of them.
  it('opens only the link on Enter, and the row on Enter from the table', async () => {
    const openRow = vi.fn();
    const openOwner = vi.fn();
    const selectRow = vi.fn();
    await act(async () =>
      root.render(
        <PanelLayoutTestProvider>
          <KeyboardProvider>
            <ZoomProvider>
              <GridTable
                data={rows}
                columns={[
                  createTextColumn<(typeof rows)[number]>('owner', 'Owner', () => 'web', {
                    onClick: openOwner,
                  }),
                ]}
                keyExtractor={(item) => item.id}
                onRowClick={openRow}
                onRowPointerClick={selectRow}
              />
            </ZoomProvider>
          </KeyboardProvider>
        </PanelLayoutTestProvider>
      )
    );
    const table = requireValue(
      container.querySelector<HTMLElement>('table[tabindex="0"]'),
      'table'
    );
    const link = requireValue(
      container.querySelector<HTMLButtonElement>('.gridtable-row button'),
      'owner link'
    );
    const keydown = async (key: string) =>
      act(async () => {
        document.activeElement?.dispatchEvent(
          new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true })
        );
      });
    await act(async () => table.focus());

    // A browser clicks the focused button on Enter, with no pointer (detail 0); jsdom does not.
    await act(async () => link.focus());
    await keydown('Enter');
    await act(async () => link.click());
    expect(openOwner).toHaveBeenCalledTimes(1);
    expect(openRow).not.toHaveBeenCalled();
    expect(selectRow).not.toHaveBeenCalled();
    expect(document.activeElement).toBe(link);

    await act(async () => table.focus());
    await keydown('Enter');
    expect(openRow).toHaveBeenCalledTimes(1);
    expect(openOwner).toHaveBeenCalledTimes(1);

    // The mouse still marks the link's row, before and after which Enter opens the link alone.
    await act(async () => {
      link.dispatchEvent(new Event('pointerdown', { bubbles: true }));
      link.dispatchEvent(new MouseEvent('click', { bubbles: true, detail: 1 }));
    });
    expect(openOwner).toHaveBeenCalledTimes(2);
    expect(selectRow).toHaveBeenCalledTimes(1);
    await act(async () => link.focus());
    await act(async () => link.click());
    expect(openOwner).toHaveBeenCalledTimes(3);
    expect(selectRow).toHaveBeenCalledTimes(1);
    expect(openRow).toHaveBeenCalledTimes(1);
  });

  it('recovers table focus when the current row control disappears', async () => {
    const render = async (data: typeof rows) =>
      act(async () =>
        root.render(
          <PanelLayoutTestProvider>
            <KeyboardProvider>
              <ZoomProvider>
                <GridTable
                  data={data}
                  keyExtractor={(item) => item.id}
                  virtualization={{ enabled: false }}
                  columns={[
                    {
                      key: 'action',
                      header: 'Action',
                      render: () => <button type="button">Open</button>,
                    },
                  ]}
                />
              </ZoomProvider>
            </KeyboardProvider>
          </PanelLayoutTestProvider>
        )
      );
    await render(rows);
    const table = requireValue(
      container.querySelector<HTMLElement>('table[tabindex="0"]'),
      'table'
    );
    const button = requireValue(
      container.querySelector<HTMLElement>('.gridtable-row button'),
      'action'
    );
    await act(async () => button.focus());
    await render([]);
    expect(document.activeElement).toBe(table);
    expect(getTabbableElements(container)).not.toContain(button);
  });

  it.each([false, true])(
    'retains row activation and hover ownership (empty: %s)',
    async (empty) => {
      const onRowClick = vi.fn();
      await act(async () =>
        root.render(
          <PanelLayoutTestProvider>
            <KeyboardProvider>
              <ZoomProvider>
                <GridTable
                  data={empty ? [] : rows}
                  columns={[
                    ...columns,
                    {
                      key: 'action',
                      header: 'Action',
                      render: () => (
                        <button type="button" aria-label="Row action">
                          Action
                        </button>
                      ),
                    },
                  ]}
                  keyExtractor={(item) => item.id}
                  onRowClick={onRowClick}
                  virtualization={{ enabled: false }}
                />
              </ZoomProvider>
            </KeyboardProvider>
          </PanelLayoutTestProvider>
        )
      );
      const table = requireValue(
        container.querySelector<HTMLElement>('table[tabindex="0"]'),
        'table'
      );
      await act(async () => {
        table.focus();
      });
      await act(async () => {
        table.dispatchEvent(
          new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true })
        );
      });
      expect(onRowClick).toHaveBeenCalledTimes(empty ? 0 : 1);
      if (empty) {
        return;
      }
      const button = requireValue(
        container.querySelector<HTMLElement>('[aria-label="Row action"]'),
        'row action'
      );
      const row = requireValue(container.querySelector<HTMLElement>('.gridtable-row'), 'row');
      await act(async () => button.focus());
      await act(async () => {
        row.dispatchEvent(
          new MouseEvent('mouseover', { bubbles: true, relatedTarget: document.body })
        );
      });
      expect(row.classList.contains('gridtable-row--focused')).toBe(false);
      await act(async () => {
        row.dispatchEvent(
          new MouseEvent('mouseout', { bubbles: true, relatedTarget: document.body })
        );
      });
      await act(async () => {
        button.dispatchEvent(
          new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true })
        );
      });
      expect(onRowClick).toHaveBeenCalledTimes(1);
    }
  );

  it.each([false, true])(
    'visits the header between filters and body through app navigation (empty: %s)',
    async (empty) => {
      await act(async () => {
        root.render(
          <PanelLayoutTestProvider>
            <KeyboardProvider>
              <ZoomProvider>
                <AppRegionNavigation />
                <main data-app-region="content" tabIndex={-1}>
                  <GridTable
                    data={empty ? [] : rows}
                    columns={columns.map((column) => ({ ...column, sortable: true }))}
                    keyExtractor={(item) => item.id}
                    filters={{ enabled: true }}
                    onSort={vi.fn()}
                  />
                </main>
              </ZoomProvider>
            </KeyboardProvider>
          </PanelLayoutTestProvider>
        );
      });
      const sortButton = requireValue(
        container.querySelector<HTMLButtonElement>('.gridtable-sort-button'),
        'sort button'
      );
      const table = requireValue(
        container.querySelector<HTMLTableElement>('table[tabindex="0"]'),
        'table'
      );
      const targets = getTabbableElements(container);
      const lastFilter = requireValue(targets[targets.indexOf(sortButton) - 1], 'last filter');

      await act(async () => lastFilter.focus());
      const forward = new KeyboardEvent('keydown', { key: 'Tab', bubbles: true, cancelable: true });
      await act(async () => {
        lastFilter.dispatchEvent(forward);
      });
      expect(forward.defaultPrevented).toBe(true);
      expect(document.activeElement).toBe(sortButton);

      await act(async () => table.focus());
      const backward = new KeyboardEvent('keydown', {
        key: 'Tab',
        shiftKey: true,
        bubbles: true,
        cancelable: true,
      });
      await act(async () => {
        table.dispatchEvent(backward);
      });
      expect(backward.defaultPrevented).toBe(true);
      expect(document.activeElement).toBe(sortButton);
    }
  );

  it('gates paging and row menus by the focused table, including after blur and refocus', async () => {
    const nextPage = vi.fn();
    await act(async () => {
      root.render(
        <PanelLayoutTestProvider>
          <KeyboardProvider>
            <ZoomProvider>
              <GridTable
                data={rows}
                columns={columns}
                keyExtractor={(item) => item.id}
                enableContextMenu
                getCustomContextMenuItems={() => [{ label: 'Inspect row', onClick: vi.fn() }]}
                onPageNext={nextPage}
                canPageNext
              />
              <input aria-label="Outside table" />
            </ZoomProvider>
          </KeyboardProvider>
        </PanelLayoutTestProvider>
      );
    });

    const table = requireValue(
      container.querySelector<HTMLTableElement>('table[tabindex="0"]'),
      'table'
    );
    const input = requireValue(container.querySelector('input'), 'outside input');
    const press = async (target: HTMLElement, init: KeyboardEventInit) => {
      const event = new KeyboardEvent('keydown', { bubbles: true, cancelable: true, ...init });
      await act(async () => target.dispatchEvent(event));
      return event;
    };
    const pageKey = { key: 'ArrowRight', ctrlKey: true };

    await act(async () => table.focus());
    expect((await press(table, pageKey)).defaultPrevented).toBe(true);
    expect(nextPage).toHaveBeenCalledTimes(1);

    await act(async () => input.focus());
    expect((await press(input, pageKey)).defaultPrevented).toBe(false);
    expect(nextPage).toHaveBeenCalledTimes(1);
    expect((await press(input, { key: 'F10', shiftKey: true })).defaultPrevented).toBe(false);
    expect(document.querySelector('[role="menu"]')).toBeNull();

    await act(async () => table.focus());
    await press(table, pageKey);
    expect(nextPage).toHaveBeenCalledTimes(2);
    await press(table, { key: 'F10', shiftKey: true });
    expect(document.querySelector('[role="menu"]')?.textContent).toContain('Inspect row');
  });

  it('moves the only row highlight with the keyboard focus, clearing a selection left behind', async () => {
    await act(async () => {
      root.render(
        <PanelLayoutTestProvider>
          <KeyboardProvider>
            <ZoomProvider>
              <SelectableTable />
            </ZoomProvider>
          </KeyboardProvider>
        </PanelLayoutTestProvider>
      );
    });
    const table = requireValue(
      container.querySelector<HTMLTableElement>('table[tabindex="0"]'),
      'table'
    );
    const row = (name: string) =>
      requireValue(
        container.querySelector<HTMLElement>(`[data-row-key="cluster-a|${name}"]`),
        `row ${name}`
      );
    const highlighted = () =>
      ['a', 'b', 'c'].filter(
        (name) =>
          row(name).classList.contains('gridtable-row--focused') ||
          row(name).classList.contains('gridtable-row--selected')
      );
    const press = async (key: string) =>
      act(async () =>
        table.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true }))
      );

    // Focusing the table focuses the first row; Space opens its detail and selects it.
    await act(async () => table.focus());
    await press(' ');
    expect(row('a').classList.contains('gridtable-row--selected')).toBe(true);

    await press('ArrowDown');
    expect(highlighted()).toEqual(['b']);
    await press('End');
    expect(highlighted()).toEqual(['c']);

    // Space still acts where the keyboard now is.
    await press(' ');
    expect(row('c').classList.contains('gridtable-row--selected')).toBe(true);
    expect(highlighted()).toEqual(['c']);
  });

  it('does nothing on Space in a table without expandable rows, while Enter still opens the row', async () => {
    const onRowClick = vi.fn();
    await act(async () => {
      root.render(
        <PanelLayoutTestProvider>
          <KeyboardProvider>
            <ZoomProvider>
              <GridTable
                data={rows}
                columns={columns}
                keyExtractor={(item) => item.id}
                onRowClick={onRowClick}
              />
            </ZoomProvider>
          </KeyboardProvider>
        </PanelLayoutTestProvider>
      );
    });
    const table = requireValue(
      container.querySelector<HTMLTableElement>('table[tabindex="0"]'),
      'table'
    );
    const press = async (key: string) => {
      const event = new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true });
      await act(async () => table.dispatchEvent(event));
      return event;
    };
    await act(async () => table.focus());

    // Space has no meaning here: it opens nothing, and the table claims it so
    // the browser does not scroll the table a page either.
    expect((await press(' ')).defaultPrevented).toBe(true);
    expect(onRowClick).not.toHaveBeenCalled();

    await press('Enter');
    expect(onRowClick).toHaveBeenCalledExactlyOnceWith(rows[0]);
  });
});
