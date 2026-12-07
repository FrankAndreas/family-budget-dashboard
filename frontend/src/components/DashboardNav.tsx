import { useTranslation } from 'react-i18next';
import { areaOf, type Area, type AreaTabs, type SubTab } from '../navigation';

interface Props {
    areas: AreaTabs[];
    active: SubTab | 'settings';
    // The sub-tab each area opens with: the one last shown there
    lastTab: Record<Area, SubTab>;
    onSelect: (tab: SubTab) => void;
}

// The three areas and the shown area's sub-tabs (design 2026-12-07). From tablet width: the areas on top, the
// sub-tabs below; on a phone the areas are a bar at the bottom, in reach of the thumb, and the sub-tabs a switch on top
export default function DashboardNav({ areas, active, lastTab, onSelect }: Props) {
    const { t } = useTranslation();
    const activeArea = active === 'settings' ? null : areaOf(active);
    const subTabs = areas.find(({ area }) => area === activeArea)?.tabs ?? [];
    // "📒 Bookkeeping" → the icon and the name
    const split = (area: Area) => {
        const [icon, ...name] = t(`dashboard.areas.${area}`).split(' ');
        return { icon, name: name.join(' ') };
    };
    const subTabRow = (className: string) => activeArea && subTabs.length > 1 && (
        <nav aria-label={split(activeArea).name} className={className}>
            {subTabs.map(tab => (
                <button key={tab} type="button" onClick={() => onSelect(tab)}
                    aria-current={active === tab ? 'page' : undefined}
                    className={`flex-auto sm:flex-1 min-w-0 whitespace-nowrap py-2 px-2 sm:px-3 rounded-lg text-sm sm:text-base font-semibold transition-all ${active === tab
                        ? 'bg-accent/20 text-ink border-2 border-accent'
                        : 'text-muted hover:bg-surface border-2 border-transparent'}`}>
                    {t(`dashboard.tabs.${tab}`)}
                </button>
            ))}
        </nav>
    );

    return (
        <>
            {/* From tablet width up: the areas, and the area's sub-tabs below them */}
            <div className="hidden sm:block mb-4 sm:mb-6 space-y-2">
                <nav aria-label={t('dashboard.areasLabel')} className="glass-card p-2 flex gap-2">
                    {areas.map(({ area }) => (
                        <button key={area} type="button" onClick={() => onSelect(lastTab[area])}
                            aria-current={activeArea === area ? 'page' : undefined}
                            className={`flex-1 whitespace-nowrap py-3 px-4 rounded-lg font-semibold transition-all ${activeArea === area
                                ? 'bg-accent/20 text-ink border-2 border-accent'
                                : 'text-muted hover:bg-surface border-2 border-transparent'}`}>
                            {t(`dashboard.areas.${area}`)}
                        </button>
                    ))}
                </nav>
                {subTabRow('flex gap-2 px-2')}
            </div>

            {/* Phone: the sub-tabs as a switch on top */}
            {subTabRow('sm:hidden glass-card p-1 mb-4 flex gap-1')}

            {/* Phone: the areas at the bottom */}
            <nav aria-label={t('dashboard.areasLabel')}
                className="sm:hidden fixed bottom-0 inset-x-0 z-40 bg-surface-strong backdrop-blur border-t border-line pb-[env(safe-area-inset-bottom)] flex">
                {areas.map(({ area }) => (
                    <button key={area} type="button" onClick={() => onSelect(lastTab[area])} aria-label={t(`dashboard.areas.${area}`)}
                        aria-current={activeArea === area ? 'page' : undefined}
                        className={`flex-1 flex flex-col items-center py-2 min-h-14 ${activeArea === area ? 'text-accent' : 'text-muted'}`}>
                        <span className="text-xl leading-none" aria-hidden>{split(area).icon}</span>
                        <span className="text-[11px] mt-1 font-semibold" aria-hidden>{split(area).name}</span>
                    </button>
                ))}
            </nav>
        </>
    );
}
