import { useId } from 'react';
import { useI18n } from '@/i18n/I18nProvider';
import type { SearchParams } from '@/types/search';

interface SortPickerProps {
  value: SearchParams['sort'];
  onChange: (v: SearchParams['sort']) => void;
}

export function SortPicker({ value, onChange }: SortPickerProps) {
  const { t } = useI18n();
  const id = useId();
  return (
    <div>
      <label htmlFor={id} className="field-label">
        {t('search.sort')}
      </label>
      <select
        id={id}
        value={value ?? ''}
        onChange={(e) => onChange(e.target.value as SearchParams['sort'])}
        className="input-field"
      >
        <option value="relevance">{t('search.sortRelevance')}</option>
        <option value="recent">{t('search.sortRecent')}</option>
        <option value="closing_soon">{t('search.sortClosingSoon')}</option>
        <option value="quality">{t('search.sortQuality')}</option>
        <option value="salary_high">{t('search.sortSalary')}</option>
      </select>
    </div>
  );
}
