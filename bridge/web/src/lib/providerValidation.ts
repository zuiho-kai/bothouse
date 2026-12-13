import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import type { GlobalProvider, ProviderModel } from '@/api/providers';

const filled = (value?: string) => !!value?.trim();
const hasModelEntries = (models?: ProviderModel[]) => !!models?.some(m => !!m.model?.trim());

// The management API applies the same floor: a provider may omit any one field
// (keyless local endpoints and CLI-default endpoints are valid), but a provider
// with no effective setting at all carries no provider-specific configuration.
export function hasEffectiveProviderConfig(p: Partial<GlobalProvider>): boolean {
  if (filled(p.api_key) || filled(p.base_url) || filled(p.model) || filled(p.thinking)) return true;
  if (Object.keys(p.env || {}).length > 0 || hasModelEntries(p.models)) return true;
  if (Object.values(p.endpoints || {}).some(filled)) return true;
  if (Object.values(p.agent_models || {}).some(filled)) return true;
  if (Object.values(p.agent_model_lists || {}).some(hasModelEntries)) return true;
  return filled(p.codex?.wire_api) || Object.keys(p.codex?.http_headers || {}).length > 0;
}

export function useProviderFormValidation(provider: GlobalProvider) {
  const { t } = useTranslation();
  const [submitted, setSubmitted] = useState(false);
  const [saveError, setSaveError] = useState('');
  const valid = hasEffectiveProviderConfig(provider);
  const error = submitted && !valid ? t('providers.incompleteError', { name: provider.name }) : saveError;

  function validate() {
    setSubmitted(true);
    setSaveError('');
    return valid;
  }

  function reset() {
    setSubmitted(false);
    setSaveError('');
  }

  return { error, validate, setSaveError, reset };
}

export function formatProviderMissingFields(missing: string[] | undefined, t: (key: string) => string): string {
  return (missing || []).map(field => {
    if (field === 'api_key') return 'API Key';
    if (field === 'base_url') return t('providers.baseUrl');
    if (field === 'model') return t('providers.model');
    return field;
  }).join(' · ');
}
