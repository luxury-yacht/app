/**
 * frontend/src/ui/settings/sections/AppearanceSection.tsx
 *
 * Appearance tab content: Mode (System/Light/Dark) and Theme. The color
 * controls edit one saved theme — this window's theme until another theme's
 * edit button picks it — and save each change to it as you go. While this tab
 * is open the window previews the edited theme. Saved themes are renamed,
 * re-patterned, reordered, added, and deleted here too.
 */

import type { types } from '@core/backend-api/models';
import { ErrorSurface } from '@shared/components/errors/ErrorSurface';
import {
  AppearanceModeIcon,
  DarkModeIcon,
  LightModeIcon,
} from '@shared/components/icons/SettingsIcons';
import {
  CheckIcon,
  CloseIcon,
  DeleteIcon,
  EditIcon,
  PlusIcon,
} from '@shared/components/icons/SharedIcons';
import ConfirmationModal from '@shared/components/modals/ConfirmationModal';
import ToggleSwitch from '@shared/components/ToggleSwitch';
import Tooltip from '@shared/components/Tooltip';
import { errorHandler } from '@utils/errorHandler';
import {
  type Dispatch,
  Fragment,
  type SetStateAction,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
} from 'react';
import { useAppearanceMode } from '@/core/contexts/AppearanceModeContext';
import {
  type AppearanceMode,
  getPreferenceMetadata,
  type ThemeChanges,
} from '@/core/settings/appPreferences';
import {
  DEFAULT_THEME_FIELDS,
  type ThemeMode,
  type ThemeModeColors,
  themeFieldKeys,
  themeModeColors,
} from '@/core/settings/themeFields';
import { useMatchedWindowTheme } from '@/core/settings/useWindowTheme';
import { setWindowThemePreview } from '@/core/settings/windowTheme';
import { changeAppearanceMode } from '@/utils/appearanceMode';
import AppearanceColorControl from './AppearanceColorControl';
import { SettingRow, SettingsChoiceButtons } from './SettingsControls';
import {
  handleRowEditorKeyDown,
  type ListReorder,
  listRowClassName,
  ReorderHandle,
  SettingsList,
  useListReorder,
  useRowEditor,
} from './SettingsReorderList';
import { type ChangeThemeFields, SAVE_DELAY_MS, ThemeTintControls } from './ThemeTintControls';
import { useThemeAutosave } from './useThemeAutosave';
import { useThemes } from './useThemes';

const DEFAULT_THEME_ID = 'default';

/** The built-in accent and link colors an empty theme field leaves in place. */
const BUILT_IN_ACCENT: Record<ThemeMode, string> = { light: '#326ce5', dark: '#f59e0b' };
const BUILT_IN_LINK: Record<ThemeMode, string> = { light: '#525252', dark: '#aaaaaa' };

const isDefaultTheme = (theme: types.Theme) => theme.id === DEFAULT_THEME_ID;

const findTheme = (themes: readonly types.Theme[], id: string | null | undefined) =>
  themes.find((theme) => theme.id === id);

interface EditedTheme {
  /** The theme the controls edit, with its unsaved changes; null before any theme is known. */
  edited: types.Theme | null;
  /** The theme this window uses. */
  ownThemeId: string | null;
  pick: (themeId: string) => void;
  change: ChangeThemeFields;
  /** Saves changes to a theme after the edits before it; resolves to whether it saved. */
  save: (themeId: string, changes: ThemeChanges) => Promise<boolean>;
  /** Adds a theme after the edits before it; resolves to whether it was added. */
  create: (theme: types.Theme) => Promise<boolean>;
  /** Drops a theme's unsaved edits, then deletes it once the edits before it have saved. */
  remove: (themeId: string) => Promise<void>;
}

interface ThemeWrites {
  createThemeEntry: (theme: types.Theme) => Promise<void>;
  updateThemeEntry: (id: string, changes: ThemeChanges) => Promise<void>;
  deleteThemeEntry: (id: string) => Promise<void>;
}

/** Changes made to one theme that have not finished saving. */
interface UnsavedChanges {
  themeId: string;
  changes: ThemeChanges;
}

/**
 * The saved theme the color controls edit: the picked theme, else this
 * window's theme, else the default. Edits show at once over the latest saved
 * theme and save as you go, each sending only the fields it changed; the
 * unsaved changes are dropped once their saves finish or fail, showing the
 * saved theme again. The window previews the edited theme until unmount.
 */
function useEditedTheme(themes: readonly types.Theme[], writes: ThemeWrites): EditedTheme {
  const ownTheme = useMatchedWindowTheme();
  const [pickedThemeId, setPickedThemeId] = useState<string | null>(null);
  const [unsaved, setUnsaved] = useState<UnsavedChanges | null>(null);
  const autosave = useThemeAutosave(writes.updateThemeEntry, () => setUnsaved(null));
  const saved =
    findTheme(themes, pickedThemeId) ??
    findTheme(themes, ownTheme?.id) ??
    findTheme(themes, DEFAULT_THEME_ID) ??
    ownTheme;
  const edited = useMemo(
    () => (saved && unsaved?.themeId === saved.id ? { ...saved, ...unsaved.changes } : saved),
    [saved, unsaved]
  );

  useEffect(() => {
    setWindowThemePreview(edited);
  }, [edited]);
  useEffect(() => () => setWindowThemePreview(null), []);

  const change: ChangeThemeFields = (changes, delayMs) => {
    if (!edited) {
      return;
    }
    const themeId = edited.id;
    setUnsaved((current) => ({
      themeId,
      changes: current?.themeId === themeId ? { ...current.changes, ...changes } : changes,
    }));
    if (delayMs === undefined) {
      void autosave.save(themeId, changes);
    } else {
      autosave.queue(themeId, changes, delayMs);
    }
  };

  const create = async (theme: types.Theme) => {
    try {
      await autosave.afterSaves(() => writes.createThemeEntry(theme));
      return true;
    } catch (error) {
      errorHandler.handle(error, { action: 'saveTheme' });
      return false;
    }
  };

  const remove = (themeId: string) => {
    autosave.discard(themeId);
    setUnsaved((current) => (current?.themeId === themeId ? null : current));
    return autosave.afterSaves(() => writes.deleteThemeEntry(themeId));
  };

  return {
    edited,
    ownThemeId: ownTheme?.id ?? null,
    pick: setPickedThemeId,
    change,
    save: autosave.save,
    create,
    remove,
  };
}

const appearanceModeOptions = [
  { value: 'system', label: 'System', icon: AppearanceModeIcon },
  { value: 'light', label: 'Light', icon: LightModeIcon },
  { value: 'dark', label: 'Dark', icon: DarkModeIcon },
] as const;

/** How themes work, shown from the Theme heading's help icon. */
const THEME_HELP = (
  <>
    Luxury Yacht themes use a simple palette, derived from a single color that you choose here. Each
    theme stores colors for both light and dark modes. Switch between modes while editing the theme
    to preview how it will look in each mode.
    <br />
    <br />
    When saving a theme, you can specify a cluster name pattern to match. The first theme whose
    pattern matches the active cluster name will be used for that cluster. For example, you can
    create a red theme that matches <code>*prod*</code> names, and a green theme that matches{' '}
    <code>*dev*</code> names. You can drag and drop themes to reorder them.
    <br />
    <br />
    Click the Edit button on a saved theme to start editing that theme. The default theme can be
    modified but cannot be deleted or reordered.
  </>
);

function ThemeColorControls({
  colors,
  mode,
  onChange,
}: Readonly<{
  colors: ThemeModeColors;
  mode: ThemeMode;
  onChange: ChangeThemeFields;
}>) {
  const elementIdPrefix = useId();
  const keys = themeFieldKeys[mode];
  return (
    <>
      <ThemeTintControls tint={colors.tint} mode={mode} onChange={onChange} />

      <SettingRow
        title="Preserve background"
        help="Don't include the main background color in tinting. This can help keep proper contrast for text."
      >
        <ToggleSwitch
          id={`${elementIdPrefix}-palette-preserve-background`}
          checked={colors.tint.preserveBackground}
          onChange={(enabled) => onChange({ [keys.preserveBackground]: enabled })}
          ariaLabel="Preserve background"
        />
      </SettingRow>

      <AppearanceColorControl
        title="Accent color"
        help="Used for active states, focus, and other elements that require emphasis."
        value={colors.accent}
        defaultColor={BUILT_IN_ACCENT[mode]}
        onChange={(hex) => onChange({ [keys.accent]: hex }, SAVE_DELAY_MS)}
        onReset={() => onChange({ [keys.accent]: '' })}
      />

      <AppearanceColorControl
        title="Link color"
        help="Color of inline links in throughout the app."
        value={colors.link}
        defaultColor={BUILT_IN_LINK[mode]}
        onChange={(hex) => onChange({ [keys.link]: hex }, SAVE_DELAY_MS)}
        onReset={() => onChange({ [keys.link]: '' })}
      />
    </>
  );
}

type ThemeDraft = { name: string; clusterPattern: string };

const EMPTY_THEME_DRAFT: ThemeDraft = { name: '', clusterPattern: '' };

/** The fields of `draft` that differ from the values the editor opened with. */
const changedDraftFields = (draft: ThemeDraft, opened: ThemeDraft): ThemeChanges =>
  Object.fromEntries(
    (Object.keys(draft) as (keyof ThemeDraft)[])
      .filter((key) => draft[key] !== opened[key])
      .map((key) => [key, draft[key]])
  );

/** The open name/pattern editor's draft, error, and cancel. */
interface ThemeEditorFields {
  themeDraft: ThemeDraft;
  themePatternError: string | null;
  setThemeDraft: Dispatch<SetStateAction<ThemeDraft>>;
  setThemePatternError: (value: string | null) => void;
  onCancel: () => void;
}

interface ThemeNameEditor {
  /** The saved theme whose name and pattern are open for editing. */
  renamingThemeId: string | null;
  creatingTheme: boolean;
  fields: ThemeEditorFields;
  /** Picks a theme to edit; any theme but the default also opens its name and pattern. */
  edit: (theme: types.Theme) => void;
  startNew: () => void;
  saveRename: () => void;
  saveNew: () => void;
}

type ValidateThemePattern = (pattern: string) => Promise<types.ThemeClusterPatternValidationResult>;

/**
 * Name and pattern editing for a saved theme or a new one. Saving validates
 * the pattern first and shows a rejection inline; a new theme copies the
 * edited theme's colors and becomes the edited theme.
 */
function useThemeNameEditor(
  editor: EditedTheme,
  validateThemePattern: ValidateThemePattern
): ThemeNameEditor {
  const [renamingThemeId, setRenamingThemeId] = useState<string | null>(null);
  const [creatingTheme, setCreatingTheme] = useState(false);
  const [themeDraft, setThemeDraft] = useState<ThemeDraft>(EMPTY_THEME_DRAFT);
  const [openedDraft, setOpenedDraft] = useState<ThemeDraft>(EMPTY_THEME_DRAFT);
  const [themePatternError, setThemePatternError] = useState<string | null>(null);

  const open = (renaming: string | null, creating: boolean, draft: ThemeDraft) => {
    setRenamingThemeId(renaming);
    setCreatingTheme(creating);
    setThemeDraft(draft);
    setOpenedDraft(draft);
    setThemePatternError(null);
  };
  const close = () => open(null, false, EMPTY_THEME_DRAFT);

  // The trimmed draft once it has a name and its pattern validates.
  const validDraft = async (): Promise<ThemeDraft | null> => {
    const name = themeDraft.name.trim();
    if (!name) {
      return null;
    }
    const clusterPattern = themeDraft.clusterPattern.trim();
    setThemePatternError(null);
    const result = await validateThemePattern(clusterPattern);
    if (!result.valid) {
      setThemePatternError(result.message || 'Invalid cluster pattern.');
      return null;
    }
    return { name, clusterPattern };
  };

  const saveRename = async () => {
    const { edited } = editor;
    if (!edited || edited.id !== renamingThemeId) {
      return;
    }
    const draft = await validDraft();
    if (!draft) {
      return;
    }
    // Only what was changed here, so a name or pattern another window changed
    // while the editor was open is not written back.
    const changes = changedDraftFields(draft, openedDraft);
    if (Object.keys(changes).length === 0 || (await editor.save(edited.id, changes))) {
      close();
    }
  };

  const saveNew = async () => {
    const { edited } = editor;
    if (!edited) {
      return;
    }
    const draft = await validDraft();
    if (!draft) {
      return;
    }
    const theme = { ...edited, ...draft, id: crypto.randomUUID() };
    if (await editor.create(theme)) {
      close();
      editor.pick(theme.id);
    }
  };

  return {
    renamingThemeId,
    creatingTheme,
    fields: { themeDraft, themePatternError, setThemeDraft, setThemePatternError, onCancel: close },
    edit: (theme) => {
      editor.pick(theme.id);
      open(isDefaultTheme(theme) ? null : theme.id, false, {
        name: theme.name,
        clusterPattern: theme.clusterPattern,
      });
    },
    startNew: () => open(null, true, EMPTY_THEME_DRAFT),
    saveRename: () => void saveRename(),
    saveNew: () => void saveNew(),
  };
}

type ThemeEditorProps = ThemeEditorFields & {
  onSave: () => void;
  errorId: string;
};

const ThemeEditor = (props: ThemeEditorProps) => {
  const fieldsRef = useRowEditor(props.onCancel);
  const nameRef = useRef<HTMLInputElement>(null);
  useEffect(() => nameRef.current?.focus(), []);
  return (
    <div ref={fieldsRef} className="theme-fields">
      <input
        ref={nameRef}
        className="settings-list-input theme-name-input"
        value={props.themeDraft.name}
        onChange={(event) =>
          props.setThemeDraft((draft) => ({ ...draft, name: event.target.value }))
        }
        placeholder="Name"
        aria-label="Theme name"
        onKeyDown={(event) => handleRowEditorKeyDown(event, props.onSave)}
      />
      <input
        className="settings-list-input theme-pattern-input"
        value={props.themeDraft.clusterPattern}
        onChange={(event) => {
          props.setThemePatternError(null);
          props.setThemeDraft((draft) => ({
            ...draft,
            clusterPattern: event.target.value,
          }));
        }}
        placeholder="Pattern (optional)"
        aria-label="Cluster name pattern"
        aria-invalid={props.themePatternError ? 'true' : undefined}
        aria-describedby={props.themePatternError ? props.errorId : undefined}
        onKeyDown={(event) => handleRowEditorKeyDown(event, props.onSave)}
      />
      {props.themePatternError ? (
        <div id={props.errorId} className="theme-pattern-error">
          <ErrorSurface kind="validation" message={props.themePatternError} />
        </div>
      ) : null}
    </div>
  );
};

interface ThemeRowProps {
  elementIdPrefix: string;
  theme: types.Theme;
  /** The color controls edit this theme. */
  isEdited: boolean;
  /** This window uses this theme. */
  isOwn: boolean;
  nameEditor: ThemeNameEditor;
  drag: ListReorder;
  onDelete: (themeId: string) => void;
}

const ThemeRowFields = ({
  elementIdPrefix,
  theme,
  isOwn,
  nameEditor,
}: Pick<ThemeRowProps, 'elementIdPrefix' | 'theme' | 'isOwn' | 'nameEditor'>) => {
  if (nameEditor.renamingThemeId === theme.id) {
    return (
      <ThemeEditor
        {...nameEditor.fields}
        onSave={nameEditor.saveRename}
        errorId={`${elementIdPrefix}-theme-pattern-error-active`}
      />
    );
  }
  return (
    <div className="theme-summary">
      <span className="theme-name">{theme.name}</span>
      <span className="theme-pattern">{theme.clusterPattern || '*'}</span>
      <span className="theme-in-use">{isOwn ? 'this window' : null}</span>
    </div>
  );
};

// The keys keep a focused Cancel button from turning into Delete.
const ThemeRowActions = ({
  theme,
  isEdited,
  nameEditor,
  onDelete,
}: Pick<ThemeRowProps, 'theme' | 'isEdited' | 'nameEditor' | 'onDelete'>) => {
  if (nameEditor.renamingThemeId === theme.id) {
    const { themeDraft, onCancel } = nameEditor.fields;
    return (
      <Fragment key="editing">
        <button
          type="button"
          className="settings-list-action"
          onClick={nameEditor.saveRename}
          disabled={
            themeDraft.name === theme.name && themeDraft.clusterPattern === theme.clusterPattern
          }
          aria-label="Save name and pattern"
          title="Save name and pattern"
        >
          <CheckIcon width={16} height={16} />
        </button>
        <button
          type="button"
          className="settings-list-action"
          onClick={onCancel}
          aria-label="Cancel"
          title="Cancel name and pattern changes"
        >
          <CloseIcon width={14} height={14} />
        </button>
      </Fragment>
    );
  }
  return (
    <Fragment key="viewing">
      <button
        type="button"
        className={`settings-list-action${isEdited ? ' settings-list-action--active' : ''}`}
        data-row-editor-opener
        onClick={() => nameEditor.edit(theme)}
        aria-label="Edit theme"
        title="Edit theme"
      >
        <EditIcon width={16} height={16} />
      </button>
      {isDefaultTheme(theme) ? (
        <span className="settings-list-action-spacer" />
      ) : (
        <button
          type="button"
          className="settings-list-action settings-list-action--delete"
          onClick={() => onDelete(theme.id)}
          aria-label="Delete theme"
          title="Delete theme"
        >
          <DeleteIcon width={16} height={16} />
        </button>
      )}
    </Fragment>
  );
};

const ThemeRow = (props: ThemeRowProps) => (
  <div
    className={listRowClassName(props.theme.id, props.drag, {
      selected: props.isEdited,
      dimmed: Boolean(
        props.nameEditor.renamingThemeId && props.nameEditor.renamingThemeId !== props.theme.id
      ),
    })}
    aria-current={props.isEdited ? 'true' : undefined}
  >
    <ReorderHandle id={props.theme.id} name={props.theme.name} reorder={props.drag} />
    <ThemeRowFields {...props} />
    <ThemeRowActions {...props} />
  </div>
);

function SavedThemes({
  themes,
  loading,
  editor,
  validateThemePattern,
  reorderThemeEntries,
}: Readonly<{
  themes: types.Theme[];
  loading: boolean;
  editor: EditedTheme;
  validateThemePattern: ValidateThemePattern;
  reorderThemeEntries: (ids: string[]) => Promise<void>;
}>) {
  const elementIdPrefix = useId();
  const nameEditor = useThemeNameEditor(editor, validateThemePattern);
  const drag = useListReorder(
    themes.map((theme) => theme.id),
    (ids) => {
      reorderThemeEntries(ids).catch((error: unknown) =>
        errorHandler.handle(error, { action: 'reorderThemes' })
      );
    },
    DEFAULT_THEME_ID
  );
  const [deleteConfirmThemeId, setDeleteConfirmThemeId] = useState<string | null>(null);
  const [deletingTheme, setDeletingTheme] = useState(false);

  // The dialog stays open, its buttons disabled, until the delete (which waits
  // for queued edits to save) finishes.
  const handleDeleteThemeConfirm = async () => {
    const themeId = deleteConfirmThemeId;
    if (!themeId || deletingTheme) {
      return;
    }
    setDeletingTheme(true);
    try {
      await editor.remove(themeId);
    } catch (error) {
      errorHandler.handle(error, { action: 'deleteTheme' });
    } finally {
      setDeletingTheme(false);
      setDeleteConfirmThemeId(null);
    }
  };

  return (
    <SettingRow
      title="Saved themes"
      help={
        <>
          Themes can be automatically applied to clusters whose name matches the pattern.
          <ul className="settings-help-list">
            <li>
              Patterns support wildcards and ranges such as <code>*</code>, <code>?</code>, and{' '}
              <code>[a-z]</code>
            </li>
            <li>Themes are applied based on first match.</li>
            <li>Use the drag handles to change order.</li>
            <li>Default theme always resolves last, and matches any cluster name.</li>
          </ul>
        </>
      }
    >
      <div className="settings-list-section">
        <SettingsList loading={loading} loadingText="Loading themes...">
          {themes.map((theme) => (
            <ThemeRow
              key={theme.id}
              elementIdPrefix={elementIdPrefix}
              theme={theme}
              isEdited={editor.edited?.id === theme.id}
              isOwn={editor.ownThemeId === theme.id}
              nameEditor={nameEditor}
              drag={drag}
              onDelete={setDeleteConfirmThemeId}
            />
          ))}
          {nameEditor.creatingTheme ? (
            <div className="setting-item setting-item-surface settings-list-row settings-list-row--new">
              <span className="settings-list-drag-handle settings-list-drag-handle--placeholder" />
              <ThemeEditor
                {...nameEditor.fields}
                errorId={`${elementIdPrefix}-theme-pattern-error-new`}
                onSave={nameEditor.saveNew}
              />
              <button
                type="button"
                className="settings-list-action"
                onClick={nameEditor.saveNew}
                aria-label="Save new theme"
                title="Save new theme"
              >
                <CheckIcon width={16} height={16} />
              </button>
              <button
                type="button"
                className="settings-list-action"
                onClick={nameEditor.fields.onCancel}
                aria-label="Cancel"
                title="Cancel"
              >
                <CloseIcon width={14} height={14} />
              </button>
            </div>
          ) : (
            <button
              type="button"
              className="button generic settings-add-button"
              data-row-editor-opener
              onClick={nameEditor.startNew}
            >
              <PlusIcon width={12} height={12} />
              Save new theme
            </button>
          )}
        </SettingsList>
      </div>

      <ConfirmationModal
        isOpen={deleteConfirmThemeId !== null}
        title="Delete Theme"
        message={`Delete "${findTheme(themes, deleteConfirmThemeId)?.name || 'this theme'}"?`}
        confirmText="Confirm"
        confirmButtonClass="danger"
        busy={deletingTheme}
        onConfirm={handleDeleteThemeConfirm}
        onCancel={() => setDeleteConfirmThemeId(null)}
      />
    </SettingRow>
  );
}

function AppearanceSection() {
  const { mode, resolvedMode } = useAppearanceMode();
  const {
    themes,
    themesLoading,
    validateThemePattern,
    createThemeEntry,
    updateThemeEntry,
    deleteThemeEntry,
    reorderThemeEntries,
  } = useThemes();
  const editor = useEditedTheme(themes, { createThemeEntry, updateThemeEntry, deleteThemeEntry });
  const appearanceModeMetadata = getPreferenceMetadata('appearanceMode');
  const enabledAppearanceModeOptions = appearanceModeOptions.filter(
    (option) =>
      !appearanceModeMetadata.enumOptions ||
      appearanceModeMetadata.enumOptions.includes(option.value)
  );

  const handleAppearanceModeChange = async (nextMode: AppearanceMode) => {
    try {
      await changeAppearanceMode(nextMode);
    } catch (error) {
      errorHandler.handle(error, { action: 'setAppearanceMode', mode: nextMode });
    }
  };

  return (
    <div className="settings-panel">
      <h2 className="settings-panel-title">Appearance</h2>

      <div className="settings-subgroup-label">Mode</div>
      <hr className="settings-subgroup-divider" />

      <SettingRow title="Mode" help="Follow the system mode or choose light/dark mode.">
        <SettingsChoiceButtons
          ariaLabel="Appearance mode"
          value={mode}
          options={enabledAppearanceModeOptions}
          onChange={handleAppearanceModeChange}
        />
      </SettingRow>

      <div className="settings-subgroup-label settings-subgroup-label--with-help">
        <span>Theme</span>
        <Tooltip content={THEME_HELP} triggerLabel="Theme information" maxWidth={400} />
      </div>
      <hr className="settings-subgroup-divider" />

      <ThemeColorControls
        colors={themeModeColors(editor.edited ?? DEFAULT_THEME_FIELDS, resolvedMode)}
        mode={resolvedMode}
        onChange={editor.change}
      />

      <SavedThemes
        themes={themes}
        loading={themesLoading}
        editor={editor}
        validateThemePattern={validateThemePattern}
        reorderThemeEntries={reorderThemeEntries}
      />
    </div>
  );
}

export default AppearanceSection;
