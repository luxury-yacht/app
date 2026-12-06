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
import { errorHandler } from '@utils/errorHandler';
import {
  MAX_BRIGHTNESS_OFFSET,
  MAX_SATURATION,
  PALETTE_BRIGHTNESS_RANGE,
  PALETTE_SATURATION_RANGE,
  type PaletteTint,
} from '@utils/paletteTint';
import {
  type CSSProperties,
  type Dispatch,
  Fragment,
  type KeyboardEvent as ReactKeyboardEvent,
  type ReactNode,
  type Ref,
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
  repairThemeFieldValue,
  type ThemeChanges,
} from '@/core/settings/appPreferences';
import {
  THEME_FIELD_SPECS,
  type ThemeFieldKey,
  type ThemeFieldValues,
} from '@/core/settings/appPreferences.generated';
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
import { useThemeAutosave } from './useThemeAutosave';
import { useThemes } from './useThemes';

const DEFAULT_THEME_ID = 'default';

/** Slider drags and color-picker moves save once they pause this long. */
const SAVE_DELAY_MS = 300;

/** The built-in accent and link colors an empty theme field leaves in place. */
const BUILT_IN_ACCENT: Record<ThemeMode, string> = { light: '#326ce5', dark: '#f59e0b' };
const BUILT_IN_LINK: Record<ThemeMode, string> = { light: '#525252', dark: '#aaaaaa' };

export function reorderThemeByOffset(
  ids: string[],
  themeId: string,
  offset: -1 | 1
): string[] | null {
  const fromIndex = ids.indexOf(themeId);
  const defaultIndex = ids.indexOf(DEFAULT_THEME_ID);
  const lastCustomIndex = defaultIndex === -1 ? ids.length - 1 : defaultIndex - 1;
  const toIndex = fromIndex + offset;
  if (themeId === DEFAULT_THEME_ID || fromIndex < 0 || toIndex < 0 || toIndex > lastCustomIndex) {
    return null;
  }
  const reordered = [...ids];
  reordered.splice(fromIndex, 1);
  reordered.splice(toIndex, 0, themeId);
  return reordered;
}

// The order after dropping `themeId` on `targetId`; null when nothing moves or
// the default theme would move.
const moveThemeTo = (ids: string[], themeId: string, targetId: string): string[] | null => {
  const fromIndex = ids.indexOf(themeId);
  const toIndex = ids.indexOf(targetId);
  if (
    themeId === targetId ||
    themeId === DEFAULT_THEME_ID ||
    targetId === DEFAULT_THEME_ID ||
    fromIndex < 0 ||
    toIndex < 0
  ) {
    return null;
  }
  const reordered = [...ids];
  reordered.splice(fromIndex, 1);
  reordered.splice(toIndex, 0, themeId);
  return reordered;
};

const isDefaultTheme = (theme: types.Theme) => theme.id === DEFAULT_THEME_ID;

const findTheme = (themes: readonly types.Theme[], id: string | null | undefined) =>
  themes.find((theme) => theme.id === id);

/** Changes one color field of the edited theme; with a delay, the save waits for edits to pause. */
type ChangeThemeField = <K extends ThemeFieldKey>(
  key: K,
  value: ThemeFieldValues[K],
  delayMs?: number
) => void;

interface EditedTheme {
  /** The theme the controls edit, with its unsaved changes; null before any theme is known. */
  edited: types.Theme | null;
  /** The theme this window uses. */
  ownThemeId: string | null;
  pick: (themeId: string) => void;
  change: ChangeThemeField;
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

  const change: ChangeThemeField = (key, value, delayMs) => {
    if (!edited) {
      return;
    }
    const themeId = edited.id;
    const changes: ThemeChanges = { [key]: value };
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

type PaletteSliderStyle = CSSProperties & {
  '--palette-slider-thumb'?: string;
};

const appearanceModeOptions = [
  { value: 'system', label: 'System', icon: AppearanceModeIcon },
  { value: 'light', label: 'Light', icon: LightModeIcon },
  { value: 'dark', label: 'Dark', icon: DarkModeIcon },
] as const;

const buildPaletteSliderStyle = (thumbColor: string, background?: string): PaletteSliderStyle => ({
  '--palette-slider-thumb': thumbColor,
  ...(background ? { background } : {}),
});

const paletteFields = [
  { field: 'hue', label: 'Hue', suffix: '°' },
  { field: 'saturation', label: 'Saturation', suffix: '%' },
  { field: 'brightness', label: 'Brightness', suffix: '' },
] as const;

type PaletteField = (typeof paletteFields)[number]['field'];

const paletteSliderStyles = ({
  hue,
  saturation,
  brightness,
}: PaletteTint): Record<PaletteField, PaletteSliderStyle> => {
  const saturationOffset = (saturation / PALETTE_SATURATION_RANGE) * MAX_SATURATION;
  const lightness = Math.min(
    99,
    Math.max(1, 50 + (brightness / PALETTE_BRIGHTNESS_RANGE) * MAX_BRIGHTNESS_OFFSET)
  );
  return {
    hue: buildPaletteSliderStyle(`hsl(${hue}, 100%, 50%)`),
    saturation: buildPaletteSliderStyle(
      `hsl(${hue}, ${saturationOffset}%, 50%)`,
      `linear-gradient(to right, hsl(0, 0%, 50%), hsl(${hue}, ${MAX_SATURATION}%, 50%))`
    ),
    brightness: buildPaletteSliderStyle(`hsl(${hue}, ${saturationOffset}%, ${lightness}%)`),
  };
};

/** A tint value that becomes a text field when clicked: Enter applies a whole number; Escape or leaving cancels. */
function PaletteValue({
  label,
  value,
  suffix,
  signed,
  onCommit,
}: Readonly<{
  label: string;
  value: number;
  suffix: string;
  signed: boolean;
  onCommit: (value: number) => void;
}>) {
  const [draft, setDraft] = useState<string | null>(null);
  const inputRef = useRef<HTMLInputElement>(null);
  const editing = draft !== null;

  useEffect(() => {
    if (editing) {
      inputRef.current?.focus();
      inputRef.current?.select();
    }
  }, [editing]);

  const commit = () => {
    const parsed = Number.parseInt(draft ?? '', 10);
    setDraft(null);
    if (!Number.isNaN(parsed)) {
      onCommit(parsed);
    }
  };

  if (editing) {
    return (
      <input
        ref={inputRef}
        className="palette-slider-value palette-hex-input"
        aria-label={`${label} value`}
        value={draft}
        onChange={(e) => setDraft(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === 'Enter') {
            e.preventDefault();
            commit();
          } else if (e.key === 'Escape') {
            e.preventDefault();
            setDraft(null);
          } else {
            e.stopPropagation();
          }
        }}
        onBlur={() => setDraft(null)}
        maxLength={4}
      />
    );
  }
  return (
    <button
      type="button"
      className="palette-slider-value palette-hex-clickable"
      onClick={() => setDraft(String(value))}
      title="Click to edit value"
    >
      {signed && value > 0 ? '+' : ''}
      {value}
      {suffix}
    </button>
  );
}

function PaletteControls({
  tint,
  mode,
  onChange,
}: Readonly<{ tint: PaletteTint; mode: ThemeMode; onChange: ChangeThemeField }>) {
  const elementIdPrefix = useId();
  const keys = themeFieldKeys[mode];
  const styles = paletteSliderStyles(tint);
  // Typed and dragged values settle the way the backend repairs a saved theme.
  const change = (field: PaletteField, raw: number, delayMs?: number) =>
    onChange(keys[field], repairThemeFieldValue(keys[field], raw), delayMs);
  return (
    <SettingRow
      title="Tint"
      help="Overall tint in the UI. Hue sets the color, saturation increases the strength, and brightness lightens or darkens."
    >
      <div className="palette-tint-controls">
        {paletteFields.map(({ field, label, suffix }) => {
          const spec = THEME_FIELD_SPECS[keys[field]];
          return (
            <Fragment key={field}>
              <label htmlFor={`${elementIdPrefix}-palette-${field}`}>{label}</label>
              <input
                type="range"
                id={`${elementIdPrefix}-palette-${field}`}
                className={`palette-slider palette-slider-${field}`}
                min={spec.min}
                max={spec.max}
                value={tint[field]}
                onChange={(e) => change(field, Number(e.target.value), SAVE_DELAY_MS)}
                style={styles[field]}
              />
              <PaletteValue
                label={label}
                value={tint[field]}
                suffix={suffix}
                signed={field === 'brightness'}
                onCommit={(value) => change(field, value)}
              />
              <button
                type="button"
                className="palette-row-reset"
                onClick={() => onChange(keys[field], spec.defaultValue)}
                disabled={tint[field] === spec.defaultValue}
                title={`Reset ${label}`}
              >
                ↺
              </button>
            </Fragment>
          );
        })}
      </div>
    </SettingRow>
  );
}

function ThemeColorControls({
  colors,
  mode,
  onChange,
}: Readonly<{ colors: ThemeModeColors; mode: ThemeMode; onChange: ChangeThemeField }>) {
  const elementIdPrefix = useId();
  const keys = themeFieldKeys[mode];
  return (
    <>
      <PaletteControls tint={colors.tint} mode={mode} onChange={onChange} />

      <SettingRow
        title="Preserve background"
        help="Keep the main background color out of the tint so text on it keeps its contrast. Surfaces that share the background color stay untinted too."
      >
        <ToggleSwitch
          id={`${elementIdPrefix}-palette-preserve-background`}
          checked={colors.tint.preserveBackground}
          onChange={(enabled) => onChange(keys.preserveBackground, enabled)}
          ariaLabel="Preserve background"
        />
      </SettingRow>

      <AppearanceColorControl
        title="Accent color"
        help="Used for active states, focus, and other elements that require emphasis."
        value={colors.accent}
        defaultColor={BUILT_IN_ACCENT[mode]}
        onChange={(hex) => onChange(keys.accent, hex, SAVE_DELAY_MS)}
        onReset={() => onChange(keys.accent, '')}
      />

      <AppearanceColorControl
        title="Link color"
        help="Color of inline links in throughout the app."
        value={colors.link}
        defaultColor={BUILT_IN_LINK[mode]}
        onChange={(hex) => onChange(keys.link, hex, SAVE_DELAY_MS)}
        onReset={() => onChange(keys.link, '')}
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

interface ThemeDrag {
  draggingThemeId: string | null;
  dropTargetThemeId: string | null;
  setDraggingThemeId: (id: string | null) => void;
  setDropTargetThemeId: Dispatch<SetStateAction<string | null>>;
  drop: (targetId: string) => void;
  keyboardReorder: (themeId: string, offset: -1 | 1) => void;
}

/** Reorders saved themes by drag and drop or the arrow keys; the default theme stays last. */
function useThemeDrag(
  themes: readonly types.Theme[],
  reorderThemeEntries: (ids: string[]) => Promise<void>
): ThemeDrag {
  const [draggingThemeId, setDraggingThemeId] = useState<string | null>(null);
  const [dropTargetThemeId, setDropTargetThemeId] = useState<string | null>(null);
  const ids = themes.map((theme) => theme.id);
  const reorder = (reordered: string[] | null) => {
    if (reordered) {
      reorderThemeEntries(reordered).catch((error: unknown) =>
        errorHandler.handle(error, { action: 'reorderThemes' })
      );
    }
  };
  return {
    draggingThemeId,
    dropTargetThemeId,
    setDraggingThemeId,
    setDropTargetThemeId,
    drop: (targetId) => {
      setDraggingThemeId(null);
      setDropTargetThemeId(null);
      reorder(draggingThemeId ? moveThemeTo(ids, draggingThemeId, targetId) : null);
    },
    keyboardReorder: (themeId, offset) => reorder(reorderThemeByOffset(ids, themeId, offset)),
  };
}

const handleThemeEditorKeyDown = (
  event: ReactKeyboardEvent<HTMLInputElement>,
  onSave: () => void,
  onCancel: () => void
) => {
  if (event.key === 'Enter') {
    onSave();
    return;
  }
  if (event.key === 'Escape') {
    onCancel();
    return;
  }
  event.stopPropagation();
};

const ThemeDragHandle = ({ theme, drag }: { theme: types.Theme; drag: ThemeDrag }) => {
  if (isDefaultTheme(theme)) {
    return <span className="themes-drag-handle themes-drag-handle--placeholder" />;
  }
  return (
    <button
      type="button"
      className="themes-drag-handle"
      draggable
      onDragStart={(event) => {
        event.dataTransfer.effectAllowed = 'move';
        drag.setDraggingThemeId(theme.id);
      }}
      onDragEnd={() => {
        drag.setDraggingThemeId(null);
        drag.setDropTargetThemeId(null);
      }}
      onDragOver={(event) => {
        if (!drag.draggingThemeId) {
          return;
        }
        event.preventDefault();
        drag.setDropTargetThemeId(theme.id);
      }}
      onDragLeave={() => {
        drag.setDropTargetThemeId((current) => (current === theme.id ? null : current));
      }}
      onDrop={(event) => {
        event.preventDefault();
        drag.drop(theme.id);
      }}
      onKeyDown={(event) => {
        if (event.key !== 'ArrowUp' && event.key !== 'ArrowDown') {
          return;
        }
        event.preventDefault();
        drag.keyboardReorder(theme.id, event.key === 'ArrowUp' ? -1 : 1);
      }}
      aria-label={`Reorder ${theme.name}. Use Up and Down Arrow keys.`}
      title="Drag or use Up and Down Arrow keys to reorder"
    >
      &#x283F;
    </button>
  );
};

type ThemeEditorProps = ThemeEditorFields & {
  onSave: () => void;
  errorId: string;
  nameInputRef?: Ref<HTMLInputElement>;
};

const ThemeEditor = (props: ThemeEditorProps) => {
  return (
    <div className="theme-fields">
      <input
        ref={props.nameInputRef}
        className="theme-name-input"
        value={props.themeDraft.name}
        onChange={(event) =>
          props.setThemeDraft((draft) => ({ ...draft, name: event.target.value }))
        }
        placeholder="Name"
        aria-label="Theme name"
        onKeyDown={(event) => handleThemeEditorKeyDown(event, props.onSave, props.onCancel)}
      />
      <input
        className="theme-pattern-input"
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
        onKeyDown={(event) => handleThemeEditorKeyDown(event, props.onSave, props.onCancel)}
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
  drag: ThemeDrag;
  onDelete: (themeId: string) => void;
}

const buildThemeRowClassName = ({
  theme,
  isEdited,
  nameEditor,
  drag,
}: Pick<ThemeRowProps, 'theme' | 'isEdited' | 'nameEditor' | 'drag'>) =>
  [
    'setting-item setting-item-surface themes-table-row',
    isEdited && 'themes-table-row--selected',
    theme.id === drag.draggingThemeId && 'themes-table-row--dragging',
    theme.id === drag.dropTargetThemeId &&
      theme.id !== drag.draggingThemeId &&
      !isDefaultTheme(theme) &&
      'themes-table-row--drop-target',
    nameEditor.renamingThemeId &&
      nameEditor.renamingThemeId !== theme.id &&
      'themes-table-row--dimmed',
  ]
    .filter(Boolean)
    .join(' ');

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

const ThemeRowActions = ({
  theme,
  nameEditor,
  onDelete,
}: Pick<ThemeRowProps, 'theme' | 'nameEditor' | 'onDelete'>) => {
  if (nameEditor.renamingThemeId === theme.id) {
    const { themeDraft, onCancel } = nameEditor.fields;
    return (
      <>
        <button
          type="button"
          className="theme-action-button"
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
          className="theme-action-button"
          onClick={onCancel}
          aria-label="Cancel"
          title="Cancel name and pattern changes"
        >
          <CloseIcon width={14} height={14} />
        </button>
      </>
    );
  }
  return (
    <>
      <button
        type="button"
        className="theme-action-button"
        onClick={() => nameEditor.edit(theme)}
        aria-label="Edit theme"
        title="Edit theme"
      >
        <EditIcon width={16} height={16} />
      </button>
      {isDefaultTheme(theme) ? (
        <span className="theme-action-spacer" />
      ) : (
        <button
          type="button"
          className="theme-action-button theme-action-delete"
          onClick={() => onDelete(theme.id)}
          aria-label="Delete theme"
          title="Delete theme"
        >
          <DeleteIcon width={16} height={16} />
        </button>
      )}
    </>
  );
};

const ThemeRow = (props: ThemeRowProps) => (
  <div className={buildThemeRowClassName(props)} aria-current={props.isEdited ? 'true' : undefined}>
    <ThemeDragHandle theme={props.theme} drag={props.drag} />
    <ThemeRowFields {...props} />
    <ThemeRowActions {...props} />
  </div>
);

const ThemesTable = ({ loading, children }: { loading: boolean; children: ReactNode }) => {
  if (loading) {
    return <div className="themes-loading">Loading themes...</div>;
  }
  return <div className="themes-table">{children}</div>;
};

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
  const drag = useThemeDrag(themes, reorderThemeEntries);
  const [deleteConfirmThemeId, setDeleteConfirmThemeId] = useState<string | null>(null);
  const [deletingTheme, setDeletingTheme] = useState(false);
  const newThemeNameInputRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    if (nameEditor.creatingTheme) {
      newThemeNameInputRef.current?.focus();
    }
  }, [nameEditor.creatingTheme]);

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
          <ul className="themes-help-list">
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
      <div className="themes-section">
        <ThemesTable loading={loading}>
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
            <div className="setting-item setting-item-surface themes-table-row themes-table-row--new">
              <span className="themes-drag-handle themes-drag-handle--placeholder"></span>
              <ThemeEditor
                {...nameEditor.fields}
                nameInputRef={newThemeNameInputRef}
                errorId={`${elementIdPrefix}-theme-pattern-error-new`}
                onSave={nameEditor.saveNew}
              />
              <button
                type="button"
                className="theme-action-button"
                onClick={nameEditor.saveNew}
                aria-label="Save new theme"
                title="Save new theme"
              >
                <CheckIcon width={16} height={16} />
              </button>
              <button
                type="button"
                className="theme-action-button"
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
              className="button generic settings-add-button themes-save-new-row"
              onClick={nameEditor.startNew}
            >
              <PlusIcon width={12} height={12} />
              Save new theme
            </button>
          )}
        </ThemesTable>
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

      <div className="settings-subgroup-label">Theme</div>
      <hr className="settings-subgroup-divider" />

      <div className="settings-subgroup-description">
        Each theme stores colors for both light and dark modes. Each window uses the first theme
        whose pattern matches its cluster name -- for example, a red theme for prod clusters, blue
        for dev, etc. The controls below edit the highlighted theme (this window's, unless you pick
        another with its edit button) and save as you go. The default theme can be modified but
        cannot be deleted.
      </div>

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
