import type { AttachmentInfo } from './receipts';
import { useCallback, useEffect, useState } from 'react';
import api from './api';
import { useAuth } from './AuthContext';

export interface Split {
    id: string;
    name: string;
    // Percent per parent id
    shares: Record<string, number>;
}

export interface Overview {
    items: { kind: 'planned' | 'asset'; id: string; name: string; monthly: number; shares: Record<string, number> }[];
    totals: Record<string, number>;
}

// Swiss francs, the same text in every browser: CHF 1'234.50, CHF -22.10 (Intl's output differs between browsers)
export function money(value: number): string {
    const cents = Math.round(value * 100);
    const francs = Math.floor(Math.abs(cents) / 100).toString().replace(/\B(?=(\d{3})+(?!\d))/g, "'");
    const rest = (Math.abs(cents) % 100).toString().padStart(2, '0');
    return `CHF ${cents < 0 ? '-' : ''}${francs}.${rest}`;
}

export const describeSplit = (split: Split, nameOf: (id: string) => string) =>
    Object.entries(split.shares).map(([id, percent]) => `${nameOf(id)} ${percent}%`).join(' / ');

// The parents' preset splits (empty for children, who can't use them)
export function useSplits() {
    const [splits, setSplits] = useState<Split[]>([]);
    const [version, setVersion] = useState(0);

    // Only parents have them: a child isn't sent to ask (issue #214)
    const isParent = useAuth().user?.role === 'PARENT';

    useEffect(() => {
        if (!isParent) return;
        api.get('/api/v1/splits')
            .then(response => setSplits(response.data))
            .catch(() => setSplits([]));
    }, [version, isParent]);

    const reload = useCallback(() => setVersion(v => v + 1), []);
    return { splits: isParent ? splits : [], reload };
}

export interface Budget {
    id: string;
    // A budget is for a category or for a tag (issue #56)
    category_id: string | null;
    tag_id?: string | null;
    limit: number;
    period: string;
    // Spent in the current month (MONTHLY) or year (YEARLY), and as a percentage of the limit
    spent: number;
    percentage: number;
}

// A follow-up cost booked on an investment (repairs, service, tyres)
export interface AssetExpense { id: string; amount: number; date: string; description: string | null }

export interface Asset {
    id: string;
    name: string;
    price: number;
    purchase_date: string;
    lifespan_years: number;
    owner_id: string | null;
    split_id: string | null;
    notes: string | null;
    // Shown in each tag's group
    tag_ids: string[];
    // Sold or scrapped on this day: out of every total
    archived_on: string | null;
    // The booking that bought it, with its receipt; none: price and date are estimates
    purchase: { transaction_id: string; amount: number; date: string; attachments: AttachmentInfo[] } | null;
    // LEASE: price is the down payment, purchase_date the lease start; the rate runs until lease_end
    kind: 'PURCHASE' | 'LEASE';
    lease_rate: number | null;
    lease_months: number | null;
    lease_final: number | null;
    lease_end: string | null;
    monthly_rate: number;
    // Set-aside plus the rate: what it takes each month
    monthly_load: number;
    age_years: number;
    // Purchase date in the future: not bought yet
    planned: boolean;
    replacement_due: string;
    is_due: boolean;
    monthly_set_aside: number;
    total_cost: number;
    cost_per_year: number;
    shares: Record<string, number>;
}

const YEAR_MS = 365 * 24 * 60 * 60 * 1000;

// A running lease that ends within a year: time to decide on the buy-out
export function leaseEndsSoon(asset: Asset): boolean {
    if (!asset.lease_end || asset.archived_on) return false;
    const left = new Date(asset.lease_end).getTime() - Date.now();
    return left > 0 && left < YEAR_MS;
}

// What a set of investments costs together
export function assetTotals(assets: Asset[]) {
    const sum = (pick: (a: Asset) => number) => Math.round(assets.reduce((s, a) => s + pick(a), 0) * 100) / 100;
    const next = [...assets].sort((a, b) => a.replacement_due.localeCompare(b.replacement_due))[0];
    const leaseEnding = assets.filter(leaseEndsSoon).sort((a, b) => a.lease_end!.localeCompare(b.lease_end!))[0];
    return {
        monthly: sum(a => a.monthly_load),
        price: sum(a => a.price),
        followUps: sum(a => a.total_cost - a.price),
        total: sum(a => a.total_cost),
        perYear: sum(a => a.cost_per_year),
        next,
        // The earliest lease ending within a year
        leaseEnding,
        // Due, due within a year, or a lease ending within a year
        dueSoon: !!leaseEnding || assets.some(a => a.is_due || (new Date(a.replacement_due).getTime() > Date.now() - YEAR_MS
            && new Date(a.replacement_due).getTime() - Date.now() < YEAR_MS)),
    };
}

// Investments the current parent can see (empty for children)
export function useAssets() {
    const [assets, setAssets] = useState<Asset[]>([]);
    const [version, setVersion] = useState(0);

    // Only parents have them: a child isn't sent to ask (issue #214)
    const isParent = useAuth().user?.role === 'PARENT';

    useEffect(() => {
        if (!isParent) return;
        api.get('/api/v1/assets')
            .then(response => setAssets(response.data))
            .catch(() => setAssets([]));
    }, [version, isParent]);

    const reload = useCallback(() => setVersion(v => v + 1), []);
    return { assets: isParent ? assets : [], reload };
}

export interface PlannedCost {
    id: string;
    name: string;
    category_id: string;
    amount: number;
    frequency: 'MONTHLY' | 'YEARLY';
    due_month: number | null;
    owner_id: string | null;
    split_id: string | null;
    notes: string | null;
    monthly: number;
    next_due: string | null;
    due_soon: boolean;
    // Monthly amount per person
    shares: Record<string, number>;
}
