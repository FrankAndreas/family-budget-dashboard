import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { fetchInventoryLinks, type InventoryKind, type InventoryLinks } from '../inventory';

interface Props {
    kind: InventoryKind;
    id: string;
}

// A link into the household inventory: the things this booking or investment became, or a way to add one. Loaded when
// shown; nothing while loading, when the connection is off, or when the inventory said no
export default function InventoryButton({ kind, id }: Props) {
    const { t } = useTranslation();
    const key = `${kind}:${id}`;
    const [loaded, setLoaded] = useState<{ key: string; links: InventoryLinks } | null>(null);
    useEffect(() => {
        let gone = false;
        fetchInventoryLinks(kind, id).then(links => { if (!gone) setLoaded({ key, links }); }).catch(() => { /* no button */ });
        return () => { gone = true; };
    }, [kind, id, key]);
    const links = loaded?.key === key ? loaded.links : null;
    if (!links || !links.configured) return null;

    const count = links.visible.length + links.hidden;
    const [text, url] = count > 0
        ? [t('inventory.view', { n: count }), links.list_url]
        : links.reachable ? [t('inventory.add'), links.new_url] : [t('inventory.open'), links.new_url];
    if (!url) return null;
    return (
        <a href={url} target="_blank" rel="noopener noreferrer" className="text-accent hover:underline">{text}</a>
    );
}
