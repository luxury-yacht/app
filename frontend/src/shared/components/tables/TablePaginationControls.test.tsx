import { act } from 'react';
import * as ReactDOM from 'react-dom/client';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { requireValue } from '@/test-utils/requireValue';
import TablePaginationControls from './TablePaginationControls';

describe('TablePaginationControls', () => {
  let container: HTMLDivElement;
  let root: ReactDOM.Root;

  beforeAll(() => {
    HTMLElement.prototype.scrollIntoView = vi.fn();
  });

  beforeEach(() => {
    container = document.createElement('div');
    document.body.appendChild(container);
    root = ReactDOM.createRoot(container);
  });

  afterEach(() => {
    act(() => {
      root.unmount();
    });
    container.remove();
  });

  it.each([0, 1, 25])('hides controls for an exact total of %i items', (totalCount) => {
    act(() => {
      root.render(
        <TablePaginationControls
          idPrefix="small-table"
          pageIndex={1}
          pageSize={50}
          visibleItemCount={totalCount}
          pageSizeOptions={[25, 50, 100, 250, 500, 1000]}
          totalCount={totalCount}
          totalIsExact
          hasPrevious={false}
          hasNext={false}
          loading={false}
          onPrevious={vi.fn()}
          onNext={vi.fn()}
          onPageSizeChange={vi.fn()}
        />
      );
    });

    expect(container.querySelector('.table-pagination-controls')).toBeNull();
  });

  // A degraded result (an unreadable kind, a source still syncing) reports an
  // approximate total, but with no other page there is still nothing to page.
  it('hides controls for an approximate result that fits one page with no other page', () => {
    act(() => {
      root.render(
        <TablePaginationControls
          idPrefix="degraded-table"
          pageIndex={1}
          pageSize={50}
          visibleItemCount={3}
          pageSizeOptions={[25, 50, 100, 250, 500, 1000]}
          totalCount={3}
          totalIsExact={false}
          hasPrevious={false}
          hasNext={false}
          loading={false}
          onPrevious={vi.fn()}
          onNext={vi.fn()}
          onPageSizeChange={vi.fn()}
        />
      );
    });

    expect(container.querySelector('.table-pagination-controls')).toBeNull();
  });

  it('shows controls when an exact total exceeds the smallest page size', () => {
    act(() => {
      root.render(
        <TablePaginationControls
          idPrefix="larger-table"
          pageIndex={1}
          pageSize={50}
          visibleItemCount={26}
          pageSizeOptions={[25, 50, 100, 250, 500, 1000]}
          totalCount={26}
          totalIsExact
          hasPrevious={false}
          hasNext={false}
          loading={false}
          onPrevious={vi.fn()}
          onNext={vi.fn()}
          onPageSizeChange={vi.fn()}
        />
      );
    });

    expect(container.querySelector('.table-pagination-controls')).not.toBeNull();
  });

  it('shows controls when navigation proves an approximate result has another page', () => {
    act(() => {
      root.render(
        <TablePaginationControls
          idPrefix="approximate-table"
          pageIndex={1}
          pageSize={50}
          visibleItemCount={25}
          pageSizeOptions={[25, 50, 100, 250, 500, 1000]}
          totalCount={25}
          totalIsExact={false}
          hasPrevious={false}
          hasNext
          loading={false}
          onPrevious={vi.fn()}
          onNext={vi.fn()}
          onPageSizeChange={vi.fn()}
        />
      );
    });

    expect(container.querySelector('.table-pagination-controls')).not.toBeNull();
  });

  it('opens the rows-per-page dropdown and dispatches a supported page size', () => {
    const onPageSizeChange = vi.fn();

    act(() => {
      root.render(
        <TablePaginationControls
          idPrefix="typed"
          pageIndex={1}
          pageSize={50}
          visibleItemCount={50}
          pageSizeOptions={[25, 50, 100, 250, 500, 1000]}
          totalCount={1000}
          totalIsExact={true}
          hasPrevious={false}
          hasNext={true}
          loading={false}
          onPrevious={vi.fn()}
          onNext={vi.fn()}
          onPageSizeChange={onPageSizeChange}
        />
      );
    });

    act(() => {
      container.querySelector<HTMLElement>('[role="combobox"]')?.click();
    });

    const menu = document.body.querySelector('[role="listbox"]');
    expect(menu).not.toBeNull();

    act(() => {
      Array.from(document.body.querySelectorAll<HTMLElement>('[role="option"]'))
        .find((option) => option.textContent?.includes('250'))
        ?.click();
    });

    expect(onPageSizeChange).toHaveBeenCalledWith(250);
  });

  // Several attached tables of one view share an idPrefix; each control's id
  // (and the menu ids built from it) must still name that control alone.
  it('gives each mounted rows-per-page control its own id when tables share an idPrefix', () => {
    const controls = (key: string) => (
      <TablePaginationControls
        key={key}
        idPrefix="attached-pods"
        pageIndex={1}
        pageSize={50}
        visibleItemCount={50}
        pageSizeOptions={[25, 50, 100, 250, 500, 1000]}
        totalCount={1000}
        totalIsExact={true}
        hasPrevious={false}
        hasNext={true}
        loading={false}
        onPrevious={vi.fn()}
        onNext={vi.fn()}
        onPageSizeChange={vi.fn()}
      />
    );
    act(() => {
      root.render(
        <>
          {controls('first')}
          {controls('second')}
        </>
      );
    });

    const triggers = Array.from(container.querySelectorAll<HTMLElement>('[role="combobox"]'));
    expect(triggers).toHaveLength(2);
    for (const trigger of triggers) {
      expect(trigger.id).not.toBe('');
      expect(document.getElementById(trigger.id)).toBe(trigger);
    }
  });

  it('keeps pagination loading out of button text while disabling page navigation', () => {
    const onNext = vi.fn();

    act(() => {
      root.render(
        <TablePaginationControls
          idPrefix="typed"
          pageIndex={2}
          pageSize={100}
          visibleItemCount={100}
          pageSizeOptions={[25, 50, 100, 250, 500, 1000]}
          totalCount={1000}
          totalIsExact={false}
          hasPrevious={true}
          hasNext={true}
          loading={true}
          onPrevious={vi.fn()}
          onNext={onNext}
          onPageSizeChange={vi.fn()}
        />
      );
    });

    expect(container.textContent).toContain('101-200 of 1,000+');
    expect(container.textContent).not.toContain('Loading');

    const next = container.querySelector<HTMLButtonElement>('button[aria-label="Next page"]');
    expect(next?.disabled).toBe(true);

    act(() => {
      next?.click();
    });

    expect(onNext).not.toHaveBeenCalled();
    expect(container.querySelector('[aria-label="Page request in progress"]')).not.toBeNull();
  });

  const renderWithJump = (onPageJump: (page: number) => void) => {
    act(() => {
      root.render(
        <TablePaginationControls
          idPrefix="typed"
          pageIndex={2}
          pageSize={250}
          visibleItemCount={250}
          pageSizeOptions={[25, 50, 100, 250, 500, 1000]}
          totalCount={1068}
          totalIsExact={true}
          hasPrevious={true}
          hasNext={true}
          loading={false}
          onPrevious={vi.fn()}
          onNext={vi.fn()}
          onPageSizeChange={vi.fn()}
          onPageJump={onPageJump}
        />
      );
    });
    return requireValue(
      container.querySelector<HTMLInputElement>('.table-pagination-page-jump-input'),
      'Expected the page-jump input after rendering pagination controls'
    );
  };

  const typePage = (input: HTMLInputElement, page: string) =>
    act(() => {
      input.focus();
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(input, page);
      input.dispatchEvent(new Event('input', { bubbles: true }));
    });

  it('commits a page jump on blur (tab-out), clamped, same as Enter', () => {
    const onPageJump = vi.fn();
    const input = renderWithJump(onPageJump);

    typePage(input, '4');
    act(() => input.blur());
    expect(onPageJump).toHaveBeenCalledWith(4);

    // An out-of-range value clamps to the last page (1068/250 = 5).
    onPageJump.mockClear();
    typePage(input, '99');
    act(() => input.blur());
    expect(onPageJump).toHaveBeenCalledWith(5);
  });

  it('does not jump when the field is unchanged or empty on blur, and restores the display', () => {
    const onPageJump = vi.fn();
    const input = renderWithJump(onPageJump);

    // Tabbing through the untouched field (value equals the current page) is a no-op.
    act(() => {
      input.focus();
      input.blur();
    });
    expect(onPageJump).not.toHaveBeenCalled();
    expect(input.value).toBe('2');

    // Clearing then blurring does not jump and restores the current page.
    typePage(input, '');
    act(() => input.blur());
    expect(onPageJump).not.toHaveBeenCalled();
    expect(input.value).toBe('2');
  });

  it('keeps the landed page number and avoids resubmitting a failed jump on blur', () => {
    const onPageJump = vi.fn();
    const input = renderWithJump(onPageJump);
    typePage(input, '4');
    act(() => {
      input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
    });
    expect(onPageJump).toHaveBeenCalledWith(4);
    expect(input.value).toBe('2');
    act(() => input.blur());
    expect(onPageJump).toHaveBeenCalledTimes(1);
  });

  it('tells assistive technology the page being typed', () => {
    const input = renderWithJump(vi.fn());
    typePage(input, '4');
    expect(input.getAttribute('aria-valuenow')).toBe('4');
  });
});
