// Helpers that ui.mjs puts in front of every script it runs in the app window.
// They act on what the user can see, and throw when a target is missing so a
// wrong selector never reads as a pass.

const all = (selector, root = document) => [...root.querySelectorAll(selector)];
const visible = (selector, root = document) =>
  all(selector, root).filter((element) => element.getClientRects().length);
const text = (element) => (element?.textContent || '').replace(/\s+/g, ' ').trim();
const wait = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

// Resolves to the first truthy result of check, or null after the timeout.
const until = async (check, timeoutMs = 10000) => {
  const start = performance.now();
  while (performance.now() - start < timeoutMs) {
    const value = check();
    if (value) {
      return value;
    }
    await wait(40);
  }
  return null;
};

// A full press. The app watches pointerdown (the command palette swallows the
// rest of a press), so a bare click() leaves later clicks ignored.
const press = (element) => {
  if (!element) {
    throw new Error('nothing to press');
  }
  const options = {
    bubbles: true,
    cancelable: true,
    composed: true,
    button: 0,
    pointerId: 1,
    isPrimary: true,
  };
  element.dispatchEvent(new PointerEvent('pointerdown', options));
  element.dispatchEvent(new MouseEvent('mousedown', options));
  element.dispatchEvent(new PointerEvent('pointerup', options));
  element.dispatchEvent(new MouseEvent('mouseup', options));
  element.click();
};

const key = (element, name) => {
  element.dispatchEvent(
    new KeyboardEvent('keydown', { key: name, bubbles: true, cancelable: true })
  );
  element.dispatchEvent(new KeyboardEvent('keyup', { key: name, bubbles: true }));
};

// Types into a React-controlled field.
const type = (element, value) => {
  const prototype =
    element.tagName === 'TEXTAREA' ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
  element.focus();
  Object.getOwnPropertyDescriptor(prototype, 'value').set.call(element, value);
  element.dispatchEvent(new Event('input', { bubbles: true }));
};

// Finds a button by its accessible name, title, or text.
const button = (pattern, root = document) =>
  visible('button', root).find((element) =>
    pattern.test(element.getAttribute('aria-label') || element.title || text(element))
  );

// --- Sidebar and tables ---

const views = () =>
  all('.sidebar-item').map(
    (element) => text(element) + (element.classList.contains('active') ? '*' : '')
  );

// Opens a sidebar view by label. index picks one of several with the same label.
const go = async (label, index = 0) => {
  const item = all('.sidebar-item').filter(
    (element) => text(element).replace(/\d+$/, '') === label
  )[index];
  if (!item) {
    throw new Error(`no sidebar view ${label} in ${JSON.stringify(views())}`);
  }
  press(item);
  await wait(1200);
  return views().filter((view) => view.endsWith('*'));
};

const rows = () =>
  all('.gridtable-row').map((row) => {
    const cells = {};
    for (const cell of all('[data-column]', row)) {
      cells[cell.dataset.column] ??= text(cell);
    }
    return cells;
  });

const rowOf = (name) =>
  all('.gridtable-row').find((row) =>
    all('[data-column=name]', row).some((cell) => text(cell) === name)
  );

// --- Object panels ---

const openRow = async (name) => {
  const row = await until(() => rowOf(name), 6000);
  if (!row) {
    throw new Error(`no row ${name}`);
  }
  press(row.querySelector('.object-panel-link'));
  // The panel's own tab, so a panel that was already open does not count.
  const opened = () =>
    visible('[role=tab][data-panel-id]').some((tab) => text(tab).includes(name));
  return Boolean(await until(opened, 6000));
};

const panelTab = async (label) => {
  const tab = visible('.dockable-panel [role=tab]')
    .filter((element) => text(element).toLowerCase() === label.toLowerCase())
    .pop();
  if (!tab) {
    throw new Error(`no panel tab ${label}`);
  }
  press(tab);
  await wait(800);
};

const panelText = () =>
  visible('.dockable-panel')
    .map((element) => element.innerText.replace(/\s*\n\s*/g, ' | '))
    .join('\n');

// --- YAML editor ---

// The CodeMirror view behind the visible editor. Edits must go through it:
// execCommand with a DOM selection lands at the start of the document.
const editor = () => {
  const content = visible('.dockable-panel .cm-content').pop();
  const view = content && ((content.cmTile || content.cmView)?.view || content.cmTile?.root?.view);
  if (!view) {
    throw new Error('no visible YAML editor');
  }
  return view;
};

const replaceInEditor = (from, to) => {
  const view = editor();
  const before = view.state.doc.toString();
  const index = before.indexOf(from);
  if (index < 0) {
    throw new Error(`text not found: ${from}`);
  }
  view.dispatch({
    changes: { from: index, to: index + from.length, insert: to },
    userEvent: 'input.type',
  });
  if (view.state.doc.toString() === before) {
    throw new Error(`the editor refused the change to: ${from}`);
  }
};
