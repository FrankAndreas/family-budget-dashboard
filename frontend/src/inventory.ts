import api from './api';

// What the household inventory says about a booking or an investment (GET /api/v1/inventory/links)
export interface InventoryLinks {
    configured: boolean;
    reachable: boolean;
    // Where to add a thing taken from it, and where its things are listed
    new_url: string;
    list_url: string;
    visible: { id: string; name: string; url: string }[];
    // Things the person may not see
    hidden: number;
}

export type InventoryKind = 'transaction' | 'asset';

export async function fetchInventoryLinks(kind: InventoryKind, id: string): Promise<InventoryLinks> {
    const { data } = await api.get<InventoryLinks>('/api/v1/inventory/links', { params: { [kind]: id } });
    return data;
}

// One booking by id (the deep link /?booking=<id>)
export async function fetchTransaction<T>(id: string): Promise<T> {
    const { data } = await api.get<T>(`/api/v1/transactions/${encodeURIComponent(id)}`);
    return data;
}

// A deep link from the inventory: /?booking=<id> or /?asset=<id>; read once, then removed from the address
export function readDeepLink(): { booking: string | null; asset: string | null } {
    const params = new URLSearchParams(window.location.search);
    return { booking: params.get('booking'), asset: params.get('asset') };
}

export function clearDeepLink(): void {
    const url = new URL(window.location.href);
    if (!url.searchParams.has('booking') && !url.searchParams.has('asset')) return;
    url.searchParams.delete('booking');
    url.searchParams.delete('asset');
    window.history.replaceState(null, '', `${url.pathname}${url.search}${url.hash}`);
}
