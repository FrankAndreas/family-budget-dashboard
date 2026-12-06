import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { leaseEndsSoon, money, type Asset, type AssetExpense as Expense } from '../finance';
import { formatDate, localDay } from '../format';
import { openAttachment } from '../receipts';
import InventoryButton from './InventoryButton';

interface Props {
    asset: Asset;
    owner: string;
    // Its other tags, in whose groups it shows too
    alsoIn: string[];
    canChange: boolean;
    // The linked expenses, when its costs are open
    expenses: Expense[] | null;
    onToggleCosts: () => void;
    onEdit: () => void;
    onDelete: () => void;
    onArchive: (on: string) => void;
    onRestore: () => void;
}

// One investment: its age, when to replace it, what to set aside and what it cost so far
export default function AssetCard({ asset, owner, alsoIn, canChange, expenses, onToggleCosts, onEdit, onDelete, onArchive, onRestore }: Props) {
    const { t } = useTranslation();
    // The day it left, while asking for it
    const [leftOn, setLeftOn] = useState<string | null>(null);
    const used = Math.min(asset.age_years / asset.lifespan_years, 1);
    const today = localDay();

    return (
        <div id={`asset-${asset.id}`} className="p-4 rounded-lg bg-surface border border-line">
            <div className="flex justify-between gap-2">
                <h3 className="font-semibold text-lg">{asset.name}</h3>
                {asset.planned && (
                    <span className="text-xs px-2 py-0.5 h-fit rounded-full bg-accent/20 text-ink">{t('investments.planned')}</span>
                )}
                {asset.is_due && (
                    <span className="text-xs px-2 py-0.5 h-fit rounded-full bg-warning/20 text-ink">{t('investments.due')}</span>
                )}
                {leaseEndsSoon(asset) && (
                    <span className="text-xs px-2 py-0.5 h-fit rounded-full bg-warning/20 text-ink">{t('investments.leaseEndsSoon')}</span>
                )}
            </div>
            <p className="text-xs text-muted">
                {owner}
                {alsoIn.length > 0 && <>{' · '}{t('investments.alsoIn', { tags: alsoIn.join(', ') })}</>}
            </p>
            <p className="text-sm mt-1">
                {t(`investments.${asset.kind === 'LEASE' ? 'downPaid' : 'boughtFor'}`, { amount: money(asset.price), date: formatDate(asset.purchase_date) })}
                {!asset.purchase && <span className="text-muted"> {t('investments.estimated')}</span>}
                {asset.purchase?.attachments.map(a => (
                    <button type="button" key={a.id} onClick={() => openAttachment(a)} title={a.filename}
                        aria-label={t('investments.openReceipt', { name: a.filename })} className="ml-2 text-accent hover:underline">📎</button>
                ))}
            </p>
            <div className="mt-3 h-2 rounded bg-pressed" role="img"
                aria-label={t('investments.age', { age: asset.age_years, lifespan: asset.lifespan_years })}>
                <div className={`h-2 rounded ${asset.is_due ? 'bg-warning' : 'bg-accent'}`}
                    style={{ width: `${used * 100}%` }} />
            </div>
            <p className="text-sm text-muted mt-1">
                {asset.planned
                    ? t('investments.plannedFor', { date: formatDate(asset.purchase_date) })
                    : t('investments.age', { age: asset.age_years, lifespan: asset.lifespan_years })}
                {' · '}
                {asset.archived_on
                    ? t('investments.archivedOn', { date: formatDate(asset.archived_on) })
                    : t('investments.replace', { year: new Date(asset.replacement_due).getFullYear() })}
            </p>
            {asset.lease_end && (
                <p className="text-sm text-muted">
                    {t(asset.monthly_rate > 0 ? 'investments.leaseUntil' : 'investments.leaseEnded', { date: formatDate(asset.lease_end) })}
                </p>
            )}
            {!asset.archived_on && (asset.monthly_rate > 0 ? (
                <p className="mt-2">
                    {t('investments.leaseLoad', { rate: money(asset.monthly_rate), saving: money(asset.monthly_set_aside), load: money(asset.monthly_load) })}
                </p>
            ) : (
                <p className="mt-2">
                    {t('investments.setAsideBefore')}<strong>{money(asset.monthly_set_aside)}</strong>{t('investments.setAsideAfter')}
                </p>
            ))}
            <div className="flex flex-wrap gap-3 mt-3 text-sm">
                <button onClick={onToggleCosts} className="text-muted hover:text-ink">
                    {expenses ? t('investments.hideCosts') : t('investments.costs')}
                </button>
                {!asset.planned && <InventoryButton kind="asset" id={asset.id} />}
                {canChange && (<>
                    {asset.archived_on ? (
                        <button onClick={onRestore} className="text-muted hover:text-ink"
                            aria-label={t('investments.restoreItem', { name: asset.name })}>{t('investments.restore')}</button>
                    ) : (<>
                        <button onClick={onEdit} className="text-muted hover:text-ink">{t('common.edit')}</button>
                        <button onClick={() => setLeftOn(leftOn ? null : today)} className="text-muted hover:text-ink"
                            aria-label={t('investments.archiveItem', { name: asset.name })}>{t('investments.archive')}</button>
                    </>)}
                    <button onClick={onDelete} className="text-muted hover:text-danger">{t('common.delete')}</button>
                </>)}
            </div>
            {leftOn && !asset.archived_on && (
                <form className="mt-3 flex flex-wrap items-end gap-2 text-sm"
                    onSubmit={(e) => { e.preventDefault(); onArchive(leftOn); setLeftOn(null); }}>
                    <label className="text-muted">{t('investments.leftOn')}
                        <input type="date" value={leftOn} min={asset.purchase_date} max={today} required
                            onChange={(e) => setLeftOn(e.target.value)}
                            className="block p-2 rounded bg-field border border-line-strong text-ink" />
                    </label>
                    <button type="submit" className="btn-primary">{t('investments.archive')}</button>
                    <button type="button" onClick={() => setLeftOn(null)} className="px-2 text-muted hover:text-ink">{t('common.cancel')}</button>
                </form>
            )}
            {expenses && (
                <div className="mt-3 pt-3 border-t border-line text-sm space-y-1">
                    {expenses.map(e => (
                        <p key={e.id} className="text-muted">
                            {formatDate(e.date)} · {e.description || t('common.noDescription')} · {money(Math.abs(e.amount))}
                        </p>
                    ))}
                    <p className="font-semibold">
                        {t('investments.total', { total: money(asset.total_cost), perYear: money(asset.cost_per_year) })}
                    </p>
                    {asset.notes && <p className="text-muted">📝 {asset.notes}</p>}
                </div>
            )}
        </div>
    );
}
