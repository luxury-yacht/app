/**
 * frontend/src/ui/modals/SettingsModal.test.tsx
 *
 * The Settings modal as the app opens it: the dialog is named by its visible
 * title, its categories are one Tab stop moved with the arrow keys, choosing a
 * category shows that section and Settings reopens on it, Escape closes it,
 * and the page cannot scroll behind it while it is open. Runs in the full app
 * with the real settings sections over the faked backend (test-utils/appState);
 * Settings opens from its menu accelerator.
 */

import { act } from 'react';
import { beforeEach, describe, expect, it } from 'vitest';
import { installAppStateHarness, type MountedApp } from '@/test-utils/appState/harness';
import { requireValue } from '@/test-utils/requireValue';

const app = installAppStateHarness();
let view: MountedApp;

const keydown = (key: string, init: KeyboardEventInit = {}) =>
  new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true, ...init });

/** Presses a key where focus is; returns the event to read whether it was claimed. */
const press = async (key: string, init: KeyboardEventInit = {}) => {
  const event = keydown(key, init);
  await act(async () => {
    (document.activeElement ?? document.body).dispatchEvent(event);
  });
  return event;
};

/** Settings > Ctrl+, outside macOS. */
const openSettings = async () => {
  await act(async () => {
    document.body.dispatchEvent(keydown(',', { ctrlKey: true }));
  });
  await app.settle();
};

const settingsOpen = () => view.owners().viewState?.isSettingsOpen;

const category = (label: string) =>
  requireValue(
    Array.from(document.querySelectorAll<HTMLButtonElement>('.modal-sidebar-item')).find(
      (button) => button.textContent === label
    ),
    `expected the ${label} category`
  );

const categoryTabStops = () =>
  Array.from(document.querySelectorAll<HTMLButtonElement>('.modal-sidebar-item')).filter(
    (button) => button.tabIndex === 0
  );

const shownSection = () =>
  document.querySelector('.settings-modal-content .settings-panel-title')?.textContent;

const closeButton = () =>
  requireValue(
    document.querySelector<HTMLButtonElement>('button[aria-label="Close Settings"]'),
    'expected the Settings close button'
  );

beforeEach(async () => {
  const dev = app.cluster({ name: 'dev', context: 'alpha' });
  app.namespaces(dev, ['default']);
  app.startScreen(dev);
  // The Appearance section lists the saved themes.
  app.backend.answer('GetThemes', () => []);
  view = await app.mountApp();
  await openSettings();
});

describe('SettingsModal', () => {
  it('creates an access-key provider and clears credential inputs after saving', async () => {
    let saved = false;
    app.backend.answer('GetAWSProfileSettings', () => ({
      assignedProfile: '',
      profiles: saved ? [{ name: 'billing', assignedClusterIds: [], accessKey: true }] : [],
    }));
    app.backend.answer('AddAWSAccessKeyProfile', () => {
      saved = true;
    });
    await act(async () => category('Cost Data').click());
    await app.settle();
    const section = requireValue(
      document.querySelector('.settings-modal-content'),
      'settings section'
    );
    const button = (label: string) =>
      requireValue(
        [...section.querySelectorAll<HTMLButtonElement>('button')].find(
          (element) => element.textContent?.trim() === label
        ),
        label
      );
    await act(async () => button('Access key').click());
    const field = (label: string) =>
      requireValue(
        [...section.querySelectorAll<HTMLLabelElement>('label')].find(
          (element) => element.textContent === label
        )?.control,
        label
      ) as HTMLInputElement;
    for (const [label, value] of [
      ['Provider name', 'billing'],
      ['Access key ID', 'fixture-id'],
      ['Secret access key', 'fixture-secret'],
      ['Session token', 'fixture-token'],
    ]) {
      await act(async () => {
        const input = field(label);
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(
          input,
          value
        );
        input.dispatchEvent(new Event('input', { bubbles: true }));
      });
    }
    await act(async () => button('Add provider').click());
    await app.settle();
    expect(app.backend.calls('AddAWSAccessKeyProfile')).toEqual([
      [
        {
          name: 'billing',
          accessKeyId: 'fixture-id',
          secretAccessKey: 'fixture-secret',
          sessionToken: 'fixture-token',
        },
      ],
    ]);
    expect(field('Secret access key').value).toBe('');
    expect(field('Session token').value).toBe('');
  });

  it('adds reusable AWS providers, assigns one, and clears the assignment to use automatic selection', async () => {
    const clusterId = view.owners().kubeconfig.selectedClusterId;
    const savedProfiles: string[] = [];
    let assignedProfile = '';
    app.backend.answer('GetAWSProfileSettings', () => ({
      assignedProfile,
      profiles: savedProfiles.map((name) => ({
        name,
        assignedClusterIds: name === assignedProfile ? [clusterId] : [],
        accessKey: false,
      })),
    }));
    app.backend.answer('AddAWSProfile', (profile) => {
      savedProfiles.push(String(profile).trim());
    });
    app.backend.answer('SetClusterAWSProfile', (_clusterId, profile) => {
      assignedProfile = String(profile);
    });
    app.backend.answer('RemoveAWSProfile', (profile) => {
      savedProfiles.splice(savedProfiles.indexOf(String(profile)), 1);
    });
    await act(async () => category('Cost Data').click());
    await app.settle();
    const input = requireValue(
      Array.from(document.querySelectorAll<HTMLLabelElement>('label')).find(
        (label) => label.textContent === 'AWS profile name'
      )?.control,
      'AWS profile input'
    );
    const add = requireValue(
      Array.from(document.querySelectorAll<HTMLButtonElement>('button')).find(
        (button) => button.textContent === 'Add provider'
      ),
      'add provider button'
    );
    for (const name of ['z-pricing', 'a-pricing']) {
      await act(async () => {
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(
          input,
          name
        );
        input.dispatchEvent(new Event('input', { bubbles: true }));
      });
      await act(async () => add.click());
      await app.settle();
    }
    expect(app.backend.calls('AddAWSProfile')).toEqual([['z-pricing'], ['a-pricing']]);
    const assignment = () =>
      requireValue(
        document.querySelector<HTMLButtonElement>('button[aria-label="Cluster AWS provider"]'),
        'profile assignment'
      );
    const choose = async (label: string) => {
      await act(async () => assignment().click());
      const option = requireValue(
        Array.from(document.querySelectorAll<HTMLElement>('.dropdown-option')).find(
          (item) => item.textContent?.trim() === label
        ),
        'profile option'
      );
      await act(async () => option.click());
      await app.settle();
    };
    const remove = () =>
      requireValue(
        document.querySelector<HTMLButtonElement>(
          'button[aria-label="Remove AWS provider a-pricing"]'
        ),
        'remove profile'
      );
    expect(assignment().textContent).toContain('Automatic · z-pricing');
    await choose('a-pricing');
    expect(app.backend.calls('SetClusterAWSProfile')).toEqual([[clusterId, 'a-pricing']]);
    expect(remove().disabled).toBe(true);
    // The provider lists the cluster that keeps it from being removed.
    expect(remove().closest('.settings-row')?.textContent).toContain(clusterId);
    await press('Escape');
    await app.settle();
    await openSettings();
    expect(assignment().textContent).toContain('a-pricing');
    await choose('Automatic · z-pricing');
    expect(app.backend.calls('SetClusterAWSProfile')).toEqual([
      [clusterId, 'a-pricing'],
      [clusterId, ''],
    ]);
    await act(async () => remove().click());
    await app.settle();
    expect(app.backend.calls('RemoveAWSProfile')).toEqual([['a-pricing']]);
  });

  it('clears every assignment of a provider, including clusters that cannot be opened, so it can be removed', async () => {
    let assignedClusterIds = ['config:removed', 'config:staging'];
    app.backend.answer('GetAWSProfileSettings', () => ({
      assignedProfile: '',
      profiles: [{ name: 'billing', assignedClusterIds, accessKey: false }],
    }));
    app.backend.answer('UnassignAWSProfile', () => {
      assignedClusterIds = [];
    });
    await act(async () => category('Cost Data').click());
    await app.settle();
    const control = (label: string) =>
      requireValue(
        document.querySelector<HTMLButtonElement>(`button[aria-label="${label}"]`),
        label
      );
    const row = () => control('Remove AWS provider billing').closest('.settings-row');
    expect(control('Remove AWS provider billing').disabled).toBe(true);
    expect(row()?.textContent).toContain('config:removed');
    expect(row()?.textContent).toContain('config:staging');

    await act(async () => control('Unassign AWS provider billing').click());
    await app.settle();
    expect(app.backend.calls('UnassignAWSProfile')).toEqual([['billing']]);
    expect(control('Remove AWS provider billing').disabled).toBe(false);
    expect(row()?.textContent).not.toContain('config:removed');
    expect(document.querySelector('button[aria-label="Unassign AWS provider billing"]')).toBeNull();
  });

  it('keeps the categories at one Tab stop and moves their focus with the arrow keys', async () => {
    expect(document.activeElement).toBe(closeButton());
    expect(categoryTabStops()).toEqual([category('Appearance')]);
    await press('Tab');
    expect(document.activeElement).toBe(category('Appearance'));
    await press('ArrowDown');
    expect(document.activeElement).toBe(category('Kubeconfigs'));
    expect(categoryTabStops()).toEqual([category('Kubeconfigs')]);
    // Moving focus does not choose the category.
    expect(category('Appearance').getAttribute('aria-current')).toBe('page');
    await press('ArrowUp');
    await press('ArrowUp');
    expect(document.activeElement).toBe(category('Advanced'));
    await press('ArrowDown');
    expect(document.activeElement).toBe(category('Appearance'));
    await press('End');
    expect(document.activeElement).toBe(category('Advanced'));
    await press('Home');
    expect(document.activeElement).toBe(category('Appearance'));
    expect((await press('ArrowDown', { altKey: true })).defaultPrevented).toBe(false);
    expect(document.activeElement).toBe(category('Appearance'));
    // Enter and Space keep their native button activation.
    expect((await press('Enter')).defaultPrevented).toBe(false);
    expect((await press(' ')).defaultPrevented).toBe(false);
  });

  it('passes Tab between the categories and the shown section', async () => {
    const firstAppearanceControl = requireValue(
      document.querySelector<HTMLButtonElement>('fieldset[aria-label="Appearance mode"] button'),
      'expected the appearance mode choices'
    );
    await press('Tab');
    await press('ArrowDown');
    await press('Tab');
    expect(document.activeElement).toBe(firstAppearanceControl);
    // Arrows inside a section belong to its controls.
    expect((await press('ArrowDown')).defaultPrevented).toBe(false);
    expect(document.activeElement).toBe(firstAppearanceControl);
    await press('Tab', { shiftKey: true });
    expect(document.activeElement).toBe(category('Kubeconfigs'));

    await act(async () => category('Display').click());
    await app.settle();
    expect(categoryTabStops()).toEqual([category('Display')]);
    expect(shownSection()).toBe('Display');
    await press('Tab', { shiftKey: true });
    expect(document.activeElement).toBe(closeButton());
    await press('Tab');
    expect(document.activeElement).toBe(category('Display'));
  });

  it('names the dialog by its visible title', () => {
    const dialog = requireValue(document.querySelector('[role="dialog"]'), 'settings dialog');
    const titleId = requireValue(dialog.getAttribute('aria-labelledby'), 'dialog label reference');
    const title = requireValue(document.getElementById(titleId), 'referenced dialog title');

    expect(dialog.contains(title)).toBe(true);
    expect(title.textContent).toContain('Settings');
  });

  it('closes on Escape and lets the page scroll again', async () => {
    expect(document.body.style.overflow).toBe('hidden');

    await press('Escape');
    await app.settle();

    expect(settingsOpen()).toBe(false);
    expect(document.body.style.overflow).toBe('');
  });

  it('shows the chosen category’s section and reopens on it', async () => {
    expect(shownSection()).toBe('Appearance');

    await act(async () => category('Display').click());
    await app.settle();
    expect(shownSection()).toBe('Display');

    await press('Escape');
    await app.settle();
    expect(settingsOpen()).toBe(false);
    await openSettings();

    expect(shownSection()).toBe('Display');
    expect(categoryTabStops()).toEqual([category('Display')]);
  });
});
