// The three areas and their sub-tabs (design 2026-12-07): what did we spend, what should we spend, what do we want
// to spend. Who sees a sub-tab is the rule of the tab it was before.

export type SubTab = 'overview' | 'analytics' | 'common' | 'budgets' | 'bills' | 'wishes' | 'investments';
export type Area = 'bookkeeping' | 'budget' | 'purchases';
export interface Viewer { isParent: boolean; hasOtherParent: boolean }
export interface AreaTabs { area: Area; tabs: SubTab[] }

const AREAS: AreaTabs[] = [
    { area: 'bookkeeping', tabs: ['overview', 'analytics', 'common'] },
    { area: 'budget', tabs: ['budgets', 'bills'] },
    { area: 'purchases', tabs: ['wishes', 'investments'] },
];

function sees(tab: SubTab, viewer: Viewer): boolean {
    // Sharing costs needs a second parent; investments and yearly bills are the parents'
    if (tab === 'common') return viewer.isParent && viewer.hasOtherParent;
    if (tab === 'investments' || tab === 'bills') return viewer.isParent;
    return true;
}

export function visibleAreas(viewer: Viewer): AreaTabs[] {
    return AREAS
        .map(({ area, tabs }) => ({ area, tabs: tabs.filter(tab => sees(tab, viewer)) }))
        .filter(({ tabs }) => tabs.length > 0);
}

export function areaOf(tab: SubTab): Area {
    return AREAS.find(({ tabs }) => tabs.includes(tab))!.area;
}

// The person's start view if they can still see it (the second parent may have left the hub), otherwise Accounts
export function startTab(stored: string | null | undefined, viewer: Viewer): SubTab {
    const visible = visibleAreas(viewer).flatMap(({ tabs }) => tabs);
    return visible.find(tab => tab === stored) ?? 'overview';
}
