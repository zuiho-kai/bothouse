import { useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { cn } from '@/lib/utils';
import { useThemeStore } from '@/store/theme';
import {
  PALETTE_PRESETS,
  PALETTE_ROLES,
  derivePalette,
  normalizeHex,
  useCustomPaletteStore,
  type PaletteRole,
  type PaletteScheme,
} from '@/store/customPalette';

const ROLE_KEYS: Record<PaletteRole, string> = {
  accent: 'settings.paletteAccent',
  chrome: 'settings.paletteChrome',
  surface: 'settings.paletteSurface',
  own: 'settings.paletteOwn',
};

const PRESET_KEYS: Record<string, string> = {
  amber: 'settings.paletteAmber',
  seasalt: 'settings.paletteSeasalt',
  pine: 'settings.palettePine',
  iris: 'settings.paletteIris',
  rose: 'settings.paletteRose',
};

function PaletteField({ role, label, value, onChange }: {
  role: PaletteRole;
  label: string;
  value: string;
  onChange: (hex: string) => void;
}) {
  const { t } = useTranslation();
  const [text, setText] = useState(value);
  const valid = normalizeHex(text) !== null;
  useEffect(() => { setText(value); }, [value]);
  return (
    <label className="block rounded-control bg-surface-sunken px-3 py-2.5 ring-1 ring-hairline" data-palette-field={role}>
      <span className="flex items-center justify-between gap-2 text-xs font-medium text-ink-soft">
        {label}
        <span aria-hidden className="h-4 w-4 rounded-full border border-black/10 shadow-sm" style={{ backgroundColor: value }} />
      </span>
      <span className="mt-1.5 flex items-center gap-2">
        <input
          type="color"
          aria-label={t('settings.palettePicker', { label })}
          value={value.toLowerCase()}
          onChange={(e) => onChange(e.target.value)}
          className="h-8 w-10 shrink-0 cursor-pointer rounded border border-hairline bg-transparent p-0.5"
        />
        <input
          type="text"
          aria-label={t('settings.paletteHex', { label })}
          aria-invalid={!valid}
          value={text}
          onChange={(e) => {
            const next = e.target.value;
            setText(next);
            const hex = normalizeHex(next);
            if (hex) onChange(hex);
          }}
          onBlur={() => { const hex = normalizeHex(text); setText(hex ?? value); }}
          className={cn(
            'min-w-0 flex-1 rounded-control border bg-surface px-2 py-1 font-mono text-xs text-ink outline-none focus:ring-2 focus:ring-accent-text',
            valid ? 'border-hairline' : 'border-red-500',
          )}
          maxLength={7}
          placeholder="#RRGGBB"
          spellCheck={false}
        />
      </span>
      {!valid && <span className="mt-1 block text-[11px] text-red-600 dark:text-red-400">{t('settings.paletteInvalidHex')}</span>}
    </label>
  );
}

/** Editor for four colours on top of the built-in theme. Drafts preview immediately; Save persists. */
export default function CustomPaletteEditor() {
  const { t } = useTranslation();
  const resolved = useThemeStore((s) => s.resolved);
  const enabled = useCustomPaletteStore((s) => s.enabled);
  const light = useCustomPaletteStore((s) => s.light);
  const dark = useCustomPaletteStore((s) => s.dark);
  const dirty = useCustomPaletteStore((s) => s.dirty);
  const saveError = useCustomPaletteStore((s) => s.saveError);
  const savedNotice = useCustomPaletteStore((s) => s.savedNotice);
  const setEnabled = useCustomPaletteStore((s) => s.setEnabled);
  const setColor = useCustomPaletteStore((s) => s.setColor);
  const applyPreset = useCustomPaletteStore((s) => s.applyPreset);
  const undo = useCustomPaletteStore((s) => s.undo);
  const reset = useCustomPaletteStore((s) => s.reset);
  const save = useCustomPaletteStore((s) => s.save);

  const scheme: PaletteScheme = resolved;
  const colors = scheme === 'dark' ? dark : light;
  const derived = useMemo(() => derivePalette(colors), [colors]);
  const activePreset = PALETTE_PRESETS.find((p) => PALETTE_ROLES.every((role) => p[scheme][role] === colors[role]))?.id;
  const schemeLabel = t(scheme === 'dark' ? 'settings.paletteDark' : 'settings.paletteLight');
  const secondaryButton = 'rounded-control px-2.5 py-1.5 text-xs font-medium text-ink-soft hover:bg-surface-sunken hover:text-ink';
  const primaryButton = 'rounded-control bg-accent px-2.5 py-1.5 text-xs font-medium text-white shadow-ui-1 disabled:cursor-not-allowed disabled:opacity-50 dark:text-black yellow:text-gray-900';

  return (
    <div className="mt-5 border-t border-hairline pt-4" data-testid="custom-palette-editor">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h4 className="text-sm font-semibold text-ink">{t('settings.customPalette')}</h4>
          <p className="mt-1 max-w-xl text-[11px] leading-relaxed text-ink-mute">{t('settings.customPaletteHint')}</p>
        </div>
        <label className="inline-flex shrink-0 items-center gap-2 text-sm font-medium text-ink-soft">
          <input
            type="checkbox"
            role="switch"
            aria-label={t('settings.customPaletteEnable')}
            checked={enabled}
            onChange={(e) => setEnabled(e.target.checked)}
            className="h-4 w-4 accent-[rgb(var(--color-accent))]"
          />
          {t('settings.customPaletteEnable')}
        </label>
      </div>

      {enabled && (
        <div className="mt-4 space-y-4">
          <div className="flex flex-wrap items-center gap-2">
            <span className="text-xs font-medium text-ink-soft">{t('settings.palettePreset')}</span>
            {PALETTE_PRESETS.map((preset) => (
              <button
                key={preset.id}
                type="button"
                aria-pressed={activePreset === preset.id}
                onClick={() => applyPreset(preset.id)}
                className={cn(
                  'inline-flex items-center gap-1.5 rounded-full border px-2.5 py-1 text-xs transition-colors',
                  activePreset === preset.id
                    ? 'border-accent bg-accent-wash font-medium text-ink'
                    : 'border-hairline text-ink-soft hover:bg-surface-sunken hover:text-ink',
                )}
              >
                <span aria-hidden className="flex -space-x-1">
                  {(['accent', 'surface', 'own'] as const).map((role) => (
                    <span key={role} className="h-3 w-3 rounded-full border border-black/10" style={{ backgroundColor: preset[scheme][role] }} />
                  ))}
                </span>
                {t(PRESET_KEYS[preset.id])}
              </button>
            ))}
          </div>

          <p className="text-[11px] leading-relaxed text-ink-mute">{t('settings.paletteEditing', { scheme: schemeLabel })}</p>

          <div className="grid gap-2 sm:grid-cols-2 lg:grid-cols-4">
            {PALETTE_ROLES.map((role) => (
              <PaletteField key={role} role={role} label={t(ROLE_KEYS[role])} value={colors[role]} onChange={(hex) => setColor(scheme, role, hex)} />
            ))}
          </div>

          <p className="rounded-control bg-surface-sunken px-3 py-2 text-xs text-ink-soft ring-1 ring-hairline" data-testid="palette-contrast">
            {t('settings.paletteContrast', { ratio: derived.minTextContrast.toFixed(1) })}
          </p>
          <p className="text-[11px] leading-relaxed text-ink-mute">{t('settings.paletteScope')}</p>
        </div>
      )}

      {(enabled || dirty || saveError || savedNotice) && (
        <div className="mt-4 flex flex-wrap items-center gap-2">
          <button type="button" className={secondaryButton} onClick={undo}>{t('settings.paletteUndo')}</button>
          <button type="button" className={secondaryButton} onClick={reset}>{t('settings.paletteReset')}</button>
          <button type="button" className={primaryButton} disabled={!dirty} onClick={save}>{t('settings.paletteSave')}</button>
          <span
            role="status"
            className={cn('text-xs', saveError ? 'text-red-600 dark:text-red-400' : 'text-ink-mute')}
          >
            {saveError ? t('settings.paletteSaveFailed') : dirty ? t('settings.paletteDirty') : savedNotice ? t('settings.paletteSaved') : ''}
          </span>
        </div>
      )}
    </div>
  );
}
