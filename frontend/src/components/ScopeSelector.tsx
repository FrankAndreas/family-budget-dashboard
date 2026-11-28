import { useTranslation } from 'react-i18next';
import type { Scope } from '../family';

interface ScopeSelectorProps {
    scopes: Scope[];
    value: string;
    onChange: (key: string) => void;
}

// Switch between the household and children with own allowance; hidden when there is nothing to choose
export default function ScopeSelector({ scopes, value, onChange }: ScopeSelectorProps) {
    const { t } = useTranslation();
    if (scopes.length <= 1) return null;

    return (
        <select
            value={value}
            onChange={(e) => onChange(e.target.value)}
            className="p-2 rounded bg-field border border-line-strong text-ink"
            aria-label={t('scopes.label')}
        >
            {scopes.map(scope => (
                <option key={scope.key} value={scope.key}>{scope.label}</option>
            ))}
        </select>
    );
}
