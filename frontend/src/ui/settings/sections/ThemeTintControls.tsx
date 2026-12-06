/**
 * frontend/src/ui/settings/sections/ThemeTintControls.tsx
 *
 * The edited theme's tint for the visible mode: a color swatch, Strength and
 * Brightness presets, and a Fine-tune colors switch that shows Tint, Strength,
 * and Brightness sliders for values between the presets. Choosing a color for
 * an untinted theme (a swatch or the Tint slider) also gives it medium
 * strength, so the change shows. Fine-tune colors turns on by itself when the
 * theme's tint already sits between the presets.
 */

import ToggleSwitch from '@shared/components/ToggleSwitch';
import {
  MAX_BRIGHTNESS_OFFSET,
  MAX_SATURATION,
  PALETTE_BRIGHTNESS_RANGE,
  PALETTE_SATURATION_RANGE,
  type PaletteTint,
} from '@utils/paletteTint';
import { type CSSProperties, Fragment, useEffect, useId, useRef, useState } from 'react';
import { repairThemeFieldValue } from '@/core/settings/appPreferences';
import { THEME_FIELD_SPECS, type ThemeFieldValues } from '@/core/settings/appPreferences.generated';
import { type ThemeMode, themeFieldKeys } from '@/core/settings/themeFields';
import { SettingRow, SettingsChoiceButtons } from './SettingsControls';

/** Slider drags and color-picker moves save once they pause this long. */
export const SAVE_DELAY_MS = 300;

/** Changes color fields of the edited theme; with a delay, the save waits for edits to pause. */
export type ChangeThemeFields = (changes: Partial<ThemeFieldValues>, delayMs?: number) => void;

const TINT_SWATCHES = [
  { label: 'Red', hue: 0 },
  { label: 'Orange', hue: 28 },
  { label: 'Yellow', hue: 50 },
  { label: 'Green', hue: 135 },
  { label: 'Teal', hue: 175 },
  { label: 'Blue', hue: 215 },
  { label: 'Purple', hue: 265 },
  { label: 'Pink', hue: 320 },
] as const;

/** The strength a color chosen for an untinted theme starts at. */
const MEDIUM_STRENGTH = 65;

const STRENGTH_PRESETS = [
  { label: 'Subtle', value: 35 },
  { label: 'Medium', value: MEDIUM_STRENGTH },
  { label: 'Strong', value: PALETTE_SATURATION_RANGE },
];

const BRIGHTNESS_PRESETS = [
  { label: 'Darker', value: -PALETTE_BRIGHTNESS_RANGE / 2 },
  { label: 'Normal', value: 0 },
  { label: 'Lighter', value: PALETTE_BRIGHTNESS_RANGE / 2 },
];

const isPreset = (presets: ReadonlyArray<{ value: number }>, value: number) =>
  presets.some((preset) => preset.value === value);

/** Whether the swatches and presets cannot show this tint (its hue only counts when tinted). */
const isBetweenPresets = ({ hue, saturation, brightness }: PaletteTint) =>
  (saturation > 0 &&
    (!TINT_SWATCHES.some((swatch) => swatch.hue === hue) ||
      !isPreset(STRENGTH_PRESETS, saturation))) ||
  !isPreset(BRIGHTNESS_PRESETS, brightness);

type PaletteSliderStyle = CSSProperties & {
  '--palette-slider-thumb'?: string;
};

const buildPaletteSliderStyle = (thumbColor: string, background?: string): PaletteSliderStyle => ({
  '--palette-slider-thumb': thumbColor,
  ...(background ? { background } : {}),
});

const paletteFields = [
  { field: 'hue', label: 'Tint', suffix: '°' },
  { field: 'saturation', label: 'Strength', suffix: '%' },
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

/** Tint (hue), Strength, and Brightness sliders, each with an editable value and a reset. */
function TintSliders({
  tint,
  mode,
  onChange,
  onHue,
}: Readonly<{
  tint: PaletteTint;
  mode: ThemeMode;
  onChange: ChangeThemeFields;
  onHue: (hue: number, delayMs?: number) => void;
}>) {
  const elementIdPrefix = useId();
  const keys = themeFieldKeys[mode];
  const styles = paletteSliderStyles(tint);
  // Typed and dragged values settle the way the backend repairs a saved theme.
  const change = (field: PaletteField, raw: number, delayMs?: number) => {
    const value = repairThemeFieldValue(keys[field], raw);
    if (field === 'hue') {
      onHue(value, delayMs);
    } else {
      onChange({ [keys[field]]: value }, delayMs);
    }
  };
  return (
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
              onClick={() => onChange({ [keys[field]]: spec.defaultValue })}
              disabled={tint[field] === spec.defaultValue}
              title={`Reset ${label}`}
            >
              ↺
            </button>
          </Fragment>
        );
      })}
    </div>
  );
}

/** "No tint" and one swatch per color; a hue between swatches presses none. */
function TintSwatches({
  tint,
  onPick,
}: Readonly<{ tint: PaletteTint; onPick: (hue: number | null) => void }>) {
  const tinted = tint.saturation > 0;
  const current = tinted ? TINT_SWATCHES.find((swatch) => swatch.hue === tint.hue) : undefined;
  let caption: string = 'No tint';
  if (tinted) {
    caption = current?.label ?? `Custom (${tint.hue}°)`;
  }
  return (
    <div className="palette-swatch-picker">
      <fieldset className="palette-swatches" aria-label="Tint color">
        <button
          type="button"
          className="palette-swatch palette-swatch--none"
          aria-label="No tint"
          title="No tint"
          aria-pressed={!tinted}
          onClick={() => onPick(null)}
        />
        {TINT_SWATCHES.map((swatch) => (
          <button
            key={swatch.label}
            type="button"
            className="palette-swatch"
            aria-label={swatch.label}
            title={swatch.label}
            aria-pressed={current === swatch}
            style={{ background: `hsl(${swatch.hue}, 65%, 50%)` }}
            onClick={() => onPick(swatch.hue)}
          />
        ))}
      </fieldset>
      <div className="palette-swatch-caption">{caption}</div>
    </div>
  );
}

/**
 * Whether Fine-tune colors is on: the user's choice, except that showing
 * another theme or mode whose tint sits between the presets turns it on.
 */
function useFineTune(view: string, tint: PaletteTint) {
  const [fineTune, setFineTune] = useState(() => ({ view, on: isBetweenPresets(tint) }));
  // Adjusted during render, so the sliders never show a frame late.
  if (fineTune.view !== view) {
    setFineTune({ view, on: fineTune.on || isBetweenPresets(tint) });
  }
  return [fineTune.on, (on: boolean) => setFineTune({ view, on })] as const;
}

export function ThemeTintControls({
  themeId,
  tint,
  mode,
  onChange,
}: Readonly<{
  /** The edited theme; Fine-tune colors turns on when it or the mode shows a tint between the presets. */
  themeId: string;
  tint: PaletteTint;
  mode: ThemeMode;
  onChange: ChangeThemeFields;
}>) {
  const keys = themeFieldKeys[mode];
  const tinted = tint.saturation > 0;
  const [fineTune, setFineTune] = useFineTune(`${themeId}:${mode}`, tint);
  // Choosing a color for an untinted theme also gives it medium strength, so the change shows.
  const changeHue = (hue: number, delayMs?: number) =>
    onChange(
      tinted ? { [keys.hue]: hue } : { [keys.hue]: hue, [keys.saturation]: MEDIUM_STRENGTH },
      delayMs
    );
  return (
    <>
      <SettingRow title="Tint" help="Overall color of the UI.">
        <TintSwatches
          tint={tint}
          onPick={(hue) => (hue === null ? onChange({ [keys.saturation]: 0 }) : changeHue(hue))}
        />
      </SettingRow>
      <SettingRow title="Strength" help="How much of the tint color shows.">
        <SettingsChoiceButtons
          ariaLabel="Tint strength"
          value={tint.saturation}
          options={STRENGTH_PRESETS}
          disabled={!tinted}
          onChange={(value) => onChange({ [keys.saturation]: value })}
        />
      </SettingRow>
      <SettingRow title="Brightness" help="Lightens or darkens the tint.">
        <SettingsChoiceButtons
          ariaLabel="Brightness"
          value={tint.brightness}
          options={BRIGHTNESS_PRESETS}
          onChange={(value) => onChange({ [keys.brightness]: value })}
        />
      </SettingRow>
      <SettingRow title="Fine-tune colors" help="Show sliders to fine-tune the values.">
        <ToggleSwitch checked={fineTune} onChange={setFineTune} ariaLabel="Fine-tune colors" />
        {fineTune ? (
          <TintSliders tint={tint} mode={mode} onChange={onChange} onHue={changeHue} />
        ) : null}
      </SettingRow>
    </>
  );
}
