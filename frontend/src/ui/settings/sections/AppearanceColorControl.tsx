import { useKeyboardSurface } from '@ui/shortcuts';
import { useId, useRef, useState } from 'react';
import { isHexColor } from '@/core/settings/appPreferences';
import { SettingRow } from './SettingsControls';
import { useValueEditorFocus } from './SettingsReorderList';

export default function AppearanceColorControl({
  title,
  help,
  value,
  defaultColor,
  onChange,
  onReset,
}: Readonly<{
  title: string;
  help: string;
  value: string;
  defaultColor: string;
  onChange: (value: string) => void;
  onReset: () => void;
}>) {
  const colorInputId = useId();
  const [isEditing, setIsEditing] = useState(false);
  const [draft, setDraft] = useState('');
  const inputRef = useRef<HTMLInputElement>(null);
  const { valueButtonRef, markEndedByBlur } = useValueEditorFocus(isEditing);

  const startEditing = () => {
    setDraft(value || defaultColor);
    setIsEditing(true);
    requestAnimationFrame(() => inputRef.current?.select());
  };

  const commitDraft = () => {
    let hex = draft.trim().toLowerCase();
    if (!hex.startsWith('#')) {
      hex = `#${hex}`;
    }
    if (/^#[0-9a-f]{3}$/.test(hex)) {
      hex = `#${hex[1]}${hex[1]}${hex[2]}${hex[2]}${hex[3]}${hex[3]}`;
    }
    if (isHexColor(hex)) {
      onChange(hex);
    }
    setIsEditing(false);
  };

  const cancelEditing = () => setIsEditing(false);
  useKeyboardSurface({
    kind: 'editor',
    rootRef: inputRef,
    active: isEditing,
    onEscape: () => {
      cancelEditing();
      return true;
    },
  });

  return (
    <SettingRow title={title} help={help} controlId={colorInputId}>
      <div className="palette-color-field">
        <input
          id={colorInputId}
          type="color"
          className="palette-accent-swatch"
          value={value || defaultColor}
          onChange={(e) => onChange(e.target.value)}
        />
        {isEditing ? (
          <input
            ref={inputRef}
            className="color-swatch-value palette-hex-input"
            aria-label={`${title} hex value`}
            value={draft}
            onChange={(e) => setDraft(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter') {
                e.preventDefault();
                commitDraft();
              } else if (e.key !== 'Escape') {
                e.stopPropagation();
              }
            }}
            onBlur={() => {
              markEndedByBlur();
              cancelEditing();
            }}
            maxLength={7}
          />
        ) : (
          <button
            ref={valueButtonRef}
            type="button"
            className="color-swatch-value palette-hex-clickable"
            onClick={startEditing}
            title="Click to edit hex value"
          >
            {value || defaultColor}
          </button>
        )}
        <button
          type="button"
          className="palette-row-reset"
          onClick={onReset}
          disabled={!value}
          title={`Reset ${title}`}
        >
          ↺
        </button>
      </div>
    </SettingRow>
  );
}
