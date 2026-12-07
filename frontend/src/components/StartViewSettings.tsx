import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import api, { errorMessage } from '../api';
import { useAuth } from '../AuthContext';
import type { AreaTabs } from '../navigation';
import Section from './Section';

// Settings → what the app opens with (design 2026-12-07): stored with the person, so the same on every device
export default function StartViewSettings({ areas }: { areas: AreaTabs[] }) {
    const { t } = useTranslation();
    const { user, refreshUser } = useAuth();
    const [error, setError] = useState('');
    const visible = areas.flatMap(({ area, tabs }) => tabs.map(tab => ({ area, tab })));
    const current = visible.some(({ tab }) => tab === user?.start_view) ? user!.start_view! : 'overview';

    const choose = async (value: string) => {
        setError('');
        try {
            await api.put('/api/v1/me/start-view', { start_view: value });
            await refreshUser();
        } catch (failure) {
            setError(errorMessage(failure, t('startView.saveFailed')));
        }
    };

    return (
        <Section id="start-view" title={t('startView.title')}>
            <p className="text-muted text-sm mb-3">{t('startView.intro')}</p>
            <label className="block">
                <span className="sr-only">{t('startView.title')}</span>
                <select value={current} onChange={event => void choose(event.target.value)} className="p-2 rounded bg-field border border-line-strong text-ink w-full sm:w-auto">
                    {visible.map(({ area, tab }) => (
                        <option key={tab} value={tab}>{`${t(`dashboard.areas.${area}`)} · ${t(`dashboard.tabs.${tab}`)}`}</option>
                    ))}
                </select>
            </label>
            {error && <p role="alert" className="text-danger text-sm mt-2">{error}</p>}
        </Section>
    );
}
