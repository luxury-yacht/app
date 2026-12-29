import { readdirSync, readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { afterEach, describe, expect, it } from 'vitest';
import { requireValue } from '@/test-utils/requireValue';

const readProjectFile = (path: string) => readFileSync(resolve(process.cwd(), path), 'utf8');

const focusFill = 'rgba(50, 108, 229, 0.1)';
// jsdom can let a background shorthand overwrite a more-specific color, and
// returns different colors on repeated computed-style reads. Expand parseable
// shorthands into equivalent longhands in these focus fixtures.
const expandBackgroundShorthands = (source: string) =>
  source.replace(/\bbackground:\s*([^;{}]+);/g, (declaration, value: string) => {
    const style = document.createElement('div').style;
    style.background = value;
    if (!style.backgroundColor) {
      return declaration;
    }
    return ['color', 'image', 'position', 'size', 'repeat', 'origin', 'clip', 'attachment']
      .map((name) => `background-${name}: ${style.getPropertyValue(`background-${name}`)};`)
      .join('\n');
  });

// Resolve the theme colors explicitly because jsdom does not resolve these
// custom properties when computing the cascade.
const resolveFocusColors = (source: string) =>
  expandBackgroundShorthands(
    source
      .replace(/var\(--focus-background, var\(--color-accent-bg\)\)/g, focusFill)
      .replace(/var\(--color-accent-bg\)/g, focusFill)
      .replace(/var\(--color-accent\)/g, 'rgb(50, 108, 229)')
      .replace(/var\(--color-bg\)/g, 'rgb(255, 255, 255)')
      .replace(/var\(--color-bg-secondary\)/g, 'rgb(240, 240, 240)')
      .replace(/var\(--color-bg-tertiary\)/g, 'rgb(230, 230, 230)')
      .replace(/var\(--color-bg-tertiary, rgba\(255, 255, 255, 0\.05\)\)/g, 'rgb(230, 230, 230)')
      .replace(/var\(--dropdown-menu-bg\)/g, 'rgb(255, 255, 255)')
      .replace(/var\(--color-text\)/g, 'rgb(20, 20, 20)')
  );

// Gives every theme variable its own stand-in color, innermost first so nested
// fallbacks resolve, because jsdom does not resolve custom properties.
const resolveAllThemeVars = (source: string) => {
  const standIns = new Map<string, string>();
  let resolved = source;
  let previous = '';
  while (resolved !== previous) {
    previous = resolved;
    resolved = resolved.replace(/var\((--[\w-]+)(?:,[^()]*)?\)/g, (_match, name: string) => {
      if (!standIns.has(name)) {
        standIns.set(name, `#${(standIns.size + 1).toString(16).padStart(6, '0')}`);
      }
      return requireValue(standIns.get(name), 'stand-in color');
    });
  }
  return expandBackgroundShorthands(resolved);
};

const installStyles = (...sources: string[]) => {
  const style = document.createElement('style');
  style.textContent = sources.join('\n');
  document.head.appendChild(style);
  return style;
};

// Loads the GridTable and row-detail styles in either order. jsdom does not
// resolve theme variables, so each distinct one gets its own stand-in color
// (whichever tokens the styles use); like background, a later border-left
// shorthand would override a more specific color in jsdom, so shorthands are
// expanded first.
const installRowDetailStyles = (globalLast: boolean) => {
  const standIns = new Map<string, string>();
  const resolveThemeVars = (source: string) =>
    source
      .replace(/var\((--[a-z0-9-]+)\)/g, (_match, name: string) => {
        if (!standIns.has(name)) {
          standIns.set(name, `rgb(${standIns.size + 1}, 0, 0)`);
        }
        return requireValue(standIns.get(name), 'stand-in color');
      })
      .replace(/\bborder-left:\s*([^;{}]+);/g, (declaration, value: string) => {
        const style = document.createElement('div').style;
        style.borderLeft = value;
        return style.borderLeftColor
          ? ['width', 'style', 'color']
              .map(
                (name) => `border-left-${name}: ${style.getPropertyValue(`border-left-${name}`)};`
              )
              .join('\n')
          : declaration;
      });
  const grid = resolveThemeVars(readProjectFile('styles/components/gridtables.css'));
  const rowDetail = resolveThemeVars(
    readProjectFile('src/shared/components/tables/GridTableRowDetail.css')
  );
  return installStyles(...(globalLast ? [rowDetail, grid] : [grid, rowDetail]));
};

afterEach(() => {
  document.head.querySelectorAll('style[data-css-contract]').forEach((style) => {
    style.remove();
  });
  document.body.innerHTML = '';
  document.body.style.cursor = '';
  delete document.body.dataset.windowResizeCursor;
});

describe('strict CSS cascade contracts', () => {
  it('keeps keyboard focus distinguishable after component styles load', () => {
    const sources = [
      'styles/utilities/focus.css',
      'styles/components/buttons.css',
      'styles/components/tabs.css',
      'src/ui/layout/Sidebar.css',
      'src/ui/layout/AppHeader.css',
      'src/ui/dockable/DockablePanel.css',
      'src/shared/components/ToggleSwitch.css',
      'src/shared/components/modals/ScaleModal.css',
      'src/shared/components/tables/TablePaginationControls.css',
      'styles/components/search-input.css',
      'styles/components/inputs.css',
      'src/modules/object-panel/components/ObjectPanel/Yaml/YamlTab.css',
      'src/ui/status/SessionsStatus.css',
    ];
    const style = installStyles(
      ...sources.map((path) => resolveFocusColors(readProjectFile(path)))
    );
    style.dataset.cssContract = 'focus-background';
    document.body.innerHTML = `
      <button class="button">Button</button>
      <div class="app-header"><button class="settings-button">Settings</button></div>
      <button class="sidebar-item">Browse</button>
      <button role="tab" class="tab-item">YAML</button>
      <button class="tab-item__close">Close tab</button>
      <button class="dockable-panel__control-btn">Dock</button>
      <button class="toggle-switch">Toggle</button>
      <div class="scale-modal-footer"><button class="button">Scale</button></div>
      <button class="table-pagination-button">Next</button>
      <div class="search-input-wrapper"><input class="search-input-field" /></div>
      <div class="yaml-search-controls"><div class="find-controls"><input class="find-input" /></div></div>
      <div class="sessions-status-message"><button class="as-shell-session-jump">Session</button></div>
    `;
    for (const control of document.querySelectorAll<HTMLElement>('button, input')) {
      const idleFill = getComputedStyle(control).backgroundColor;
      control.classList.add('keyboard-programmatic-focus');
      control.focus();
      const computed = getComputedStyle(control);
      expect(computed.backgroundColor, control.outerHTML).not.toBe(idleFill);
      control.blur();
      control.classList.remove('keyboard-programmatic-focus');
      expect(getComputedStyle(control).backgroundColor, control.outerHTML).toBe(idleFill);
    }
  });

  it('leaves controls unhighlighted when WebKit marks focus visible outside keyboard navigation', () => {
    // WebKit marks a control :focus-visible when focus returns from a text
    // field, as when the command palette closes after the title bar was
    // clicked. Only the keyboard-navigation marker may highlight a control.
    const style = installStyles(
      ...[
        'styles/utilities/focus.css',
        'styles/components/tabs.css',
        'styles/components/gridtables.css',
        'src/ui/layout/AppHeader.css',
        'src/ui/dockable/DockablePanel.css',
        'src/ui/status/SessionsStatus.css',
        'src/shared/components/tables/TablePaginationControls.css',
        'src/shared/components/diff/DiffViewer.css',
        'src/modules/cluster/components/ClusterOverview.css',
      ].map((path) => resolveAllThemeVars(readProjectFile(path)))
    );
    style.dataset.cssContract = 'native-focus-visible';
    document.body.innerHTML = `
      <input class="origin" aria-label="Origin" />
      <header class="app-header"><button class="app-header-drag-control" tabindex="-1">Title</button></header>
      <button class="table-pagination-button">Next</button>
      <div class="recent-events__row--clickable" tabindex="0">Event</div>
      <div class="pod-status-card--clickable" tabindex="0">Pods</div>
      <div class="sessions-status-message">
        <button class="as-compact-icon-action">Stop</button>
        <button class="as-shell-session-jump"><span class="as-shell-open-affordance">Open</span></button>
      </div>
      <button class="gridtable-column-edit-action">Edit</button>
      <button class="gridtable-column-delete-action">Delete</button>
      <button class="gridtable-column-drag-handle">Drag</button>
      <div class="tab-item-shell">
        <button role="tab" class="tab-item">YAML</button>
        <button class="tab-item__close">Close tab</button>
      </div>
      <button class="object-diff-keyboard-control">Next change</button>
    `;
    const origin = requireValue(document.querySelector<HTMLElement>('.origin'), 'origin field');
    const appearance = (element: Element) => {
      const computed = getComputedStyle(element);
      return [
        'background-color',
        'color',
        'border-top-color',
        'border-left-color',
        'opacity',
        'width',
        'filter',
      ].map((name) => `${name}: ${computed.getPropertyValue(name)}`);
    };
    for (const control of document.querySelectorAll<HTMLElement>('button, [tabindex="0"]')) {
      // Revealed affordances belong to the control; check them, not the control.
      const watched =
        control.querySelector('.as-shell-open-affordance') ??
        (control.matches('.tab-item') ? control.nextElementSibling : null) ??
        control;
      const idle = appearance(watched);
      origin.focus();
      control.focus();
      expect(control.matches(':focus-visible'), control.outerHTML).toBe(true);
      expect(appearance(watched), control.outerHTML).toEqual(idle);
      control.blur();
    }
  });

  it('keeps a focused panel group root unfilled while its controls show keyboard focus', () => {
    // WebKit focuses an open <dialog> with :focus-visible when its native
    // window becomes key, so pointer-only users would see the whole panel fill.
    const style = installStyles(
      ...['styles/utilities/focus.css', 'src/ui/dockable/DockablePanel.css'].map((path) =>
        resolveFocusColors(readProjectFile(path))
      )
    );
    style.dataset.cssContract = 'panel-root-focus-background';
    document.body.innerHTML = `
      <dialog open class="dockable-panel" tabindex="-1">
        <button class="dockable-panel__control-btn">Dock</button>
      </dialog>
    `;
    const panel = requireValue(document.querySelector<HTMLElement>('.dockable-panel'), 'panel');
    const control = requireValue(
      document.querySelector<HTMLElement>('.dockable-panel__control-btn'),
      'panel control'
    );
    const panelFill = getComputedStyle(panel).backgroundColor;
    panel.classList.add('keyboard-programmatic-focus');
    panel.focus();
    expect(getComputedStyle(panel).backgroundColor).toBe(panelFill);

    const controlFill = getComputedStyle(control).backgroundColor;
    control.classList.add('keyboard-programmatic-focus');
    control.focus();
    expect(getComputedStyle(control).backgroundColor).not.toBe(controlFill);
  });

  it('distinguishes the sidebar keyboard preview from an inactive item', () => {
    const style = installStyles(resolveFocusColors(readProjectFile('src/ui/layout/Sidebar.css')));
    style.dataset.cssContract = 'sidebar-focus-background';
    document.body.innerHTML = '<button class="sidebar-item keyboard-preview">Browse</button>';
    const button = requireValue(document.querySelector('button'), 'sidebar preview');
    const previewFill = getComputedStyle(button).backgroundColor;
    button.classList.remove('keyboard-preview');
    expect(getComputedStyle(button).backgroundColor).not.toBe(previewFill);
  });

  it('retains a visible focus indicator when forced colors suppress box shadows', () => {
    const source = installStyles(readProjectFile('styles/utilities/focus.css'));
    source.dataset.cssContract = 'forced-color-source';
    // jsdom does not select forced-color media rules. Apply that media block
    // explicitly; rendered browser checks verify the OS-mode behavior separately.
    const sheet = requireValue(source.sheet, 'focus stylesheet');
    const forcedRules = Array.from(sheet.cssRules).flatMap((rule) => {
      if (rule instanceof CSSMediaRule && rule.conditionText === '(forced-colors: active)') {
        return Array.from(rule.cssRules).map((child) => child.cssText);
      }
      return [];
    });
    const forced = installStyles(
      ...forcedRules.map((rule) => rule.replace(/var\(--focus-system-outline-width\)/g, '2px'))
    );
    forced.dataset.cssContract = 'forced-color-focus';
    document.body.innerHTML = '<button class="keyboard-programmatic-focus">Apply</button>';
    const button = requireValue(document.querySelector('button'), 'focused button');
    button.focus();
    expect(getComputedStyle(button).outline).toContain('solid');
  });

  it('keeps the shared hidden utility authoritative without important', () => {
    const style = installStyles(readProjectFile('styles/utilities/display.css'));
    style.dataset.cssContract = 'hidden';
    const hidden = document.createElement('div');
    hidden.className = 'hidden';
    hidden.style.display = '';
    document.body.appendChild(hidden);

    expect(window.getComputedStyle(hidden).display).toBe('none');
  });

  it('keeps interactive tooltips pointer-accessible when component CSS loads before global CSS', () => {
    const style = installStyles(
      readProjectFile('src/shared/components/Tooltip.css'),
      readProjectFile('styles/components/tooltips.css')
    );
    style.dataset.cssContract = 'interactive-tooltip';
    document.body.innerHTML = '<div class="tooltip tooltip--interactive">Sessions</div>';

    const tooltip = document.querySelector<HTMLElement>('.tooltip');
    expect(window.getComputedStyle(tooltip as HTMLElement).pointerEvents).toBe('auto');
  });

  it('keeps GridTable filters outside the right-docked panel paint area', () => {
    const gridTableCSS = readProjectFile('styles/components/gridtables.css');
    const filterContainer = gridTableCSS.match(
      /\.content-body \.gridtable-filter-container \{([\s\S]*?)\}/
    )?.[1];

    expect(filterContainer).toContain('margin-right: var(--dock-right-offset, 0px)');
  });

  it.each([false, true])(
    'applies the dock offset once to a table nested in a row detail (global styles last=%s)',
    (globalLast) => {
      const grid = readProjectFile('styles/components/gridtables.css').replace(
        /var\(--dock-right-offset, 0px\)/g,
        '320px'
      );
      const rowDetail = readProjectFile('src/shared/components/tables/GridTableRowDetail.css');
      const style = installStyles(...(globalLast ? [rowDetail, grid] : [grid, rowDetail]));
      style.dataset.cssContract = 'row-detail-dock-offset';
      document.body.innerHTML = `
      <div class="content-body">
        <div class="gridtable-filter-container" id="ordinary"></div>
        <div class="gridtable-row-detail"><div class="gridtable-filter-container" id="nested"></div></div>
      </div>`;
      expect(
        window.getComputedStyle(document.querySelector('#ordinary') as HTMLElement).marginRight
      ).toBe('320px');
      expect(
        window.getComputedStyle(document.querySelector('#nested') as HTMLElement).marginRight
      ).toBe('0px');
    }
  );

  it.each([false, true])(
    'keeps the selection rail off expanded rows and their tables, and on a selected expanded row (global styles last=%s)',
    (globalLast) => {
      const style = installRowDetailStyles(globalLast);
      style.dataset.cssContract = 'row-detail-rail';
      document.body.innerHTML = `
      <div class="gridtable-row gridtable-row--selected" id="selected"></div>
      <div class="gridtable-row gridtable-row--detail-open" id="expanded"></div>
      <div class="gridtable-row-detail" id="detail"></div>
      <div class="gridtable-row gridtable-row--detail-open gridtable-row--selected" id="selected-expanded"></div>
      <div class="gridtable-row gridtable-row--detail-open gridtable-row--focused" id="focused-expanded"></div>`;
      const rail = (id: string) =>
        window.getComputedStyle(document.querySelector(`#${id}`) as HTMLElement).borderLeftColor;

      // A selected row next to an expanded table must not read as part of it.
      expect(rail('expanded')).not.toBe(rail('selected'));
      expect(rail('detail')).not.toBe(rail('selected'));
      // Expanding a row never hides that it is selected or focused.
      expect(rail('selected-expanded')).toBe(rail('selected'));
      expect(rail('focused-expanded')).toBe(rail('selected'));
    }
  );

  it.each([false, true])(
    'highlights an open row and the band around its table together, background and rail (global styles last=%s)',
    (globalLast) => {
      const style = installRowDetailStyles(globalLast);
      style.dataset.cssContract = 'row-detail-highlight';
      document.body.innerHTML = `
      <div class="gridtable-row gridtable-row--detail-open gridtable-row--selected" id="selected"></div>
      <div class="gridtable-row-detail" id="selected-detail"></div>
      <div class="gridtable-row gridtable-row--detail-open gridtable-row--focused" id="focused"></div>
      <div class="gridtable-row-detail" id="focused-detail"></div>
      <div class="gridtable-row gridtable-row--detail-open" id="open"></div>
      <div class="gridtable-row-detail" id="open-detail"></div>`;
      const computed = (id: string) =>
        window.getComputedStyle(document.querySelector(`#${id}`) as HTMLElement);
      const background = (id: string) => computed(id).backgroundColor;
      const rail = (id: string) => computed(id).borderLeftColor;

      // A highlighted row's detail takes the same highlight and rail, so the
      // group stays one block; an unselected group shows neither.
      expect(background('selected-detail')).toBe(background('selected'));
      expect(background('focused-detail')).toBe(background('focused'));
      expect(background('open-detail')).not.toBe(background('selected'));
      expect(rail('selected-detail')).toBe(rail('selected'));
      expect(rail('focused-detail')).toBe(rail('focused'));
      expect(rail('open-detail')).not.toBe(rail('selected'));
    }
  );

  it('keeps frameless window drag regions out of every header control surface', () => {
    const appHeaderCSS = readProjectFile('src/ui/layout/AppHeader.css');
    const appMenuCSS = readProjectFile('src/ui/layout/AppMenuBar.css');
    const customFrame = appHeaderCSS.match(/\.app-header--custom-frame \{([\s\S]*?)\}/)?.[1];
    const headerControls = appHeaderCSS.match(/\.app-header-controls \{([\s\S]*?)\}/)?.[1];
    const windowControls = appHeaderCSS.match(/\.app-header-window-controls \{([\s\S]*?)\}/)?.[1];
    const windowControl = appHeaderCSS.match(/\.app-header-window-control \{([\s\S]*?)\}/)?.[1];
    const menuBar = appMenuCSS.match(/\.app-menu-bar \{([\s\S]*?)\}/)?.[1];

    expect(customFrame).toContain('app-region: drag');
    expect(headerControls).toContain('--wails-draggable: no-drag');
    expect(headerControls).toContain('app-region: no-drag');
    expect(windowControls).toContain('--wails-draggable: no-drag');
    expect(windowControls).toContain('app-region: no-drag');
    expect(windowControl).toContain('--wails-draggable: no-drag');
    expect(windowControl).toContain('app-region: no-drag');
    expect(menuBar).toContain('--wails-draggable: no-drag');
    expect(menuBar).toContain('app-region: no-drag');
  });

  it('keeps the Linux window outline from intercepting input', () => {
    const appHeaderCSS = readProjectFile('src/ui/layout/AppHeader.css');
    const linuxOutline = appHeaderCSS.match(/\.app-header--linux::after \{([\s\S]*?)\}/)?.[1];

    expect(linuxOutline).toContain('pointer-events: none');
    expect(appHeaderCSS).not.toContain('.app-header--custom-frame::after');
    expect(appHeaderCSS).not.toContain('.app-header--mac::after');
  });

  it('keeps the native directional resize cursor above descendant cursor rules', () => {
    const windowResizeCursorCSS = readProjectFile('src/ui/layout/windowResizeCursor.css');
    const directionalCursors = [
      'n-resize',
      'ne-resize',
      'e-resize',
      'se-resize',
      's-resize',
      'sw-resize',
      'w-resize',
      'nw-resize',
    ] as const;

    for (const cursor of directionalCursors) {
      expect(windowResizeCursorCSS).toContain(
        `body[data-window-resize-cursor="${cursor}"] {\n  --window-resize-cursor: ${cursor};\n}`
      );
    }
    expect(windowResizeCursorCSS).toContain('body[data-window-resize-cursor] * {');
    expect(windowResizeCursorCSS).toContain('cursor: var(--window-resize-cursor) !important;');
  });

  it('keeps the workspace menu above main chrome and below blocking modals', () => {
    const appMenuCSS = readProjectFile('src/ui/layout/AppMenuBar.css');
    const elevationCSS = readProjectFile('styles/tokens/elevation.css');
    const menuBar = appMenuCSS.match(/\.app-menu-bar \{([\s\S]*?)\}/)?.[1];
    const tokenValue = (name: string) =>
      Number(elevationCSS.match(new RegExp(`--${name}:\\s*(\\d+)`))?.[1]);

    expect(menuBar).toContain('z-index: var(--z-index-app-menu)');
    expect(tokenValue('z-index-panel')).toBeLessThan(tokenValue('z-index-app-menu'));
    expect(tokenValue('z-index-app-menu')).toBeLessThan(tokenValue('z-index-modal'));
  });

  describe('modal closing lifecycle', () => {
    const modalsCss = () => readProjectFile('styles/components/modals.css');

    const ruleBlock = (css: string, selector: string) => {
      const marker = `${selector} {`;
      const start = css.indexOf(marker);
      if (start === -1) {
        return null;
      }
      return css.slice(start, css.indexOf('}', start) + 1);
    };

    it('completes closing container motion within the 200ms unmount window and holds its end state', () => {
      // Modal owners unmount the surface 200ms after adding `closing`
      // (e.g. AboutModal); a longer or non-filled animation snaps back to
      // full opacity before removal.
      const containerClosing = ruleBlock(modalsCss(), '.modal-container.closing');
      const duration = containerClosing?.match(/animation:\s*\S+\s+(\d+)ms/);
      expect(duration).not.toBeNull();
      expect(Number(duration?.[1])).toBeGreaterThan(0);
      expect(Number(duration?.[1])).toBeLessThanOrEqual(200);
      expect(containerClosing).toMatch(/\b(both|forwards)\b/);
    });
  });
});

const productionSources = () =>
  ['src', 'styles'].flatMap((root) =>
    readdirSync(resolve(process.cwd(), root), { recursive: true })
      .map((path) => `${root}/${String(path)}`)
      .filter((path) => /\.(css|tsx?)$/.test(path) && !/\.(test|stories)\.tsx?$/.test(path))
      .map((path) => ({ path, text: readProjectFile(path) }))
  );

// An undefined custom property makes its declaration invalid at computed-value
// time, so the property silently falls back to inherited or initial (error
// statuses lost their red, bordered controls drew no border), or to a fallback
// tuned for one theme (a cream warning box in dark mode).
describe('CSS custom property references', () => {
  it('reads only custom properties that a stylesheet or inline style defines', () => {
    const sources = productionSources();
    // Stylesheet declarations (`--name:`) and inline-style keys or
    // setProperty names (`'--name'`).
    const defined = new Set(
      sources.flatMap(({ text }) =>
        Array.from(text.matchAll(/(--[\w-]+)\s*:|['"`](--[\w-]+)['"`]/g), (match) =>
          String(match[1] ?? match[2])
        )
      )
    );
    // A fallback does not excuse an undefined name: it pins one hard-coded
    // value in every theme.
    const undefinedReads = sources.flatMap(({ path, text }) =>
      text.split('\n').flatMap((line, index) =>
        Array.from(line.matchAll(/var\(\s*(--[\w-]+)\s*[),]/g), (match) => String(match[1]))
          .filter((name) => !defined.has(name))
          .map((name) => `${name} at ${path}:${index + 1}`)
      )
    );

    expect(undefinedReads).toEqual([]);
  });
});

const readModeVariables = (mode: string) =>
  new Map(
    Array.from(
      readProjectFile(`styles/appearance-modes/${mode}.css`).matchAll(/(--[\w-]+):\s*([^;]+);/g),
      (match) => [String(match[1]), String(match[2])] as const
    )
  );

// The user picks the accent. A warning drawn in a green accent reads as healthy.
describe('warning colors', () => {
  it.each(['light', 'dark'])('never follow the accent in %s mode', (mode) => {
    const modeVariables = readModeVariables(mode);
    const usesAccent = (value: string): boolean =>
      Array.from(value.matchAll(/var\((--[\w-]+)/g), (match) => String(match[1])).some(
        (name) => name.startsWith('--color-accent') || usesAccent(modeVariables.get(name) ?? '')
      );
    const warnings = [...modeVariables].filter(([name]) =>
      /warning|degraded|overcommit|stale|metrics-banner/.test(name)
    );

    expect(warnings).not.toEqual([]);
    expect(warnings.filter(([, value]) => usesAccent(value)).map(([name]) => name)).toEqual([]);
  });
});

// The accent can be any color, so text of a fixed color is unreadable on some of them (white
// on yellow has a contrast of 1.5). accentColor.ts picks the text for each shade.
describe('text on the accent', () => {
  it.each(['light', 'dark'])('uses the text color of the shade it sits on in %s mode', (mode) => {
    const modeVariables = readModeVariables(mode);
    const resolveValue = (value: string): string => {
      const name = /^var\((--[\w-]+)/.exec(value)?.[1];
      const next = name && modeVariables.get(name);
      return next ? resolveValue(next) : value;
    };
    const declared = (body: string, property: string) =>
      resolveValue(new RegExp(`(?<![-\\w])${property}:\\s*([^;]+);`).exec(body)?.[1] ?? '');

    const checked: string[] = [];
    const mismatched = productionSources()
      .filter(({ path }) => path.endsWith('.css') && !path.includes('appearance-modes'))
      .flatMap(({ path, text }) =>
        Array.from(text.matchAll(/([^{}]+)\{([^{}]*)\}/g), (rule) => ({
          at: `${path}: ${String(rule[1]).trim().split('\n').pop()}`,
          shade: /^var\(--color-accent-((?:light|dark)-\d+)\)$/.exec(
            declared(String(rule[2]), 'background(?:-color)?')
          )?.[1],
          color: declared(String(rule[2]), 'color'),
        }))
      )
      .filter(({ shade, color }) => shade && color)
      .filter(({ at, shade, color }) => {
        checked.push(at);
        return color !== `var(--color-accent-${shade}-text)`;
      })
      .map(({ at, shade, color }) => `${at} draws ${color} on ${shade}`);

    expect(checked).not.toEqual([]);
    expect(mismatched).toEqual([]);
  });
});

// A `button` variant with no rule keeps the browser's default button paint: in
// dark mode a near-white pill with near-white text (the YAML tab's Reload &
// merge and the confirmation dialog's secondary action both rendered that way).
describe('button variant classes', () => {
  it('uses only button variants that a stylesheet styles', () => {
    const sources = productionSources();
    const styled = new Set(
      sources
        .filter(({ path }) => path.endsWith('.css'))
        .flatMap(({ text }) =>
          Array.from(text.matchAll(/\.button\.([a-z-]+)/g), (match) => match[1])
        )
    );
    // Literal `className="button <variant>"`, and variant props and their
    // defaults (`confirmButtonClass="danger"`, `secondaryActionButtonClass = 'x'`).
    const variantPatterns = [
      /className=["'`]button ([a-z-]+)/g,
      /ButtonClass\s*=?\s*["']([a-z-]+)["']/g,
    ];
    const unstyled = sources
      .filter(({ path }) => path.endsWith('.tsx'))
      .flatMap(({ path, text }) =>
        text.split('\n').flatMap((line, index) =>
          variantPatterns
            .flatMap((pattern) => Array.from(line.matchAll(pattern), (match) => String(match[1])))
            .filter((variant) => !styled.has(variant))
            .map((variant) => `${variant} at ${path}:${index + 1}`)
        )
      );

    expect(unstyled).toEqual([]);
  });
});
