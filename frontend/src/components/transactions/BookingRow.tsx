import { useTranslation } from 'react-i18next';
import type { BankRow, Transaction } from '../../accounts';
import { money } from '../../finance';
import { formatDate } from '../../format';
import { openAttachment } from '../../receipts';
import InventoryButton from '../InventoryButton';
import { badges, rowCategory, type Lookups } from './bookingList';

export interface RowAction { key: string; icon: string; name: string; label: string; danger?: boolean; run: () => void }

interface Props {
    transaction: Transaction;
    look: Lookups;
    canEdit: boolean;
    // What can be done with it: icons on a desktop, named buttons behind "⋯" on a phone
    actions: RowAction[];
    menuOpen: boolean;
    onMenu: (open: boolean) => void;
    // Its items, receipt files, bank lines and reconciliation shown
    expanded: boolean;
    onToggleExpanded: () => void;
    // Bank lines no booking is linked to yet, to link to this one
    unlinked: BankRow[];
    onLinkRow: (rowId: string) => void;
    onUnlinkRow: (rowId: string) => void;
    onFlag: (flag: 'receipt_expected' | 'difference_accepted', value: boolean) => void;
}

const badge = 'ml-2 inline-block whitespace-nowrap text-xs font-normal px-2 py-0.5 rounded-full';

// One booking in the list
export default function BookingRow({
    transaction, look, canEdit, actions, menuOpen, onMenu, expanded, onToggleExpanded, unlinked, onLinkRow, onUnlinkRow, onFlag
}: Props) {
    const { t } = useTranslation();
    const memberName = look.memberName(transaction.member_id);
    const assetName = look.assetName(transaction.asset_id);
    const category = rowCategory(transaction, look, t);
    // Purchases (not refunds) have the inventory link in their details
    const inInventory = look.isExpense(transaction.category_id) && transaction.amount <= 0;
    return (
        <div id={`booking-${transaction.id}`} className="px-3 py-2 sm:p-3 bg-surface rounded-lg">
            <div className="flex justify-between items-center gap-2">
                <div className="min-w-0 flex-1">
                    <p className="font-semibold break-words">
                        {transaction.description || t('transactions.noDescription')}
                        {memberName && (
                            <span className={`${badge} bg-accent-3/20 text-ink`}>
                                {t('transactions.forBadge', { name: memberName })}
                            </span>
                        )}
                        {assetName && <span className={`${badge} bg-warning/20 text-ink`}>{assetName}</span>}
                        {look.isExpense(transaction.category_id) && transaction.amount > 0 && (
                            <span className={`${badge} bg-success/20 text-ink`}>{t('transactions.refundBadge')}</span>
                        )}
                        {(transaction.split_id || transaction.split_shares) && (
                            <span className={`${badge} bg-accent/20 text-ink`}>{t('transactions.sharedBadge')}</span>
                        )}
                        {badges(transaction, t).map(b => (
                            <span key={b.text} className={`${badge} ${b.warn ? 'bg-warning/20 text-ink' : 'bg-pressed text-ink'}`}>
                                {b.text}
                            </span>
                        ))}
                    </p>
                </div>
                <div className="flex items-center gap-1 sm:gap-2 shrink-0">
                    <p className={`text-lg sm:text-xl font-bold whitespace-nowrap ${transaction.amount >= 0 ? 'text-success' : 'text-danger'}`}>
                        {transaction.amount >= 0 ? '+ ' : ''}{money(transaction.amount)}
                    </p>
                    {/* Desktop: the actions as icons */}
                    <div className="hidden sm:flex items-center gap-1">
                        {actions.map(action => (
                            <button key={action.key} onClick={action.run} title={action.label} aria-label={action.label}
                                className={`w-10 h-10 flex items-center justify-center rounded-lg text-muted hover:bg-surface transition-colors ${action.danger ? 'ml-2 hover:text-danger' : 'hover:text-accent'}`}>
                                {action.icon}
                            </button>
                        ))}
                    </div>
                    {/* Phone: one button keeps the row on one line; the actions open below it with their names */}
                    {actions.length > 0 && (
                        <button onClick={() => onMenu(!menuOpen)}
                            aria-label={t('transactions.actions')} aria-expanded={menuOpen}
                            className="sm:hidden w-10 h-10 flex items-center justify-center rounded-lg text-xl text-muted hover:bg-surface">
                            ⋯
                        </button>
                    )}
                </div>
            </div>
            {/* Under the description and amount, across the whole row: on a phone it has room there */}
            <p className="text-sm text-muted -mt-1">
                {formatDate(transaction.date)}
                {category && <span className="ml-2">· {category}</span>}
                {(transaction.items?.length || transaction.attachments?.length || transaction.bank_rows?.length || transaction.state || inInventory) ? (
                    <button onClick={onToggleExpanded} aria-expanded={expanded} className="ml-3 text-accent hover:underline">
                        {transaction.items?.length ? t('receipt.items', { count: transaction.items.length }) : ''}
                        {transaction.attachments?.length ? ` ${t('receipt.attachmentsCount', { count: transaction.attachments.length })}` : ''}
                        {transaction.bank_rows?.length ? ` ${t('reconcile.bankLines', { count: transaction.bank_rows.length })}` : ''}
                        {!transaction.items?.length && !transaction.attachments?.length && !transaction.bank_rows?.length ? t('reconcile.more') : ''}
                    </button>
                ) : null}
            </p>
            {menuOpen && (
                <div className="sm:hidden mt-2 flex flex-wrap gap-2">
                    {actions.map(action => (
                        <button key={action.key} onClick={() => { onMenu(false); action.run(); }} aria-label={action.label}
                            className={`h-10 px-3 rounded-lg border text-sm ${action.danger ? 'border-danger/40 text-danger' : 'border-line text-ink'}`}>
                            {action.icon} {action.name}
                        </button>
                    ))}
                </div>
            )}
            {expanded && (
                <div className="mt-2 pt-2 border-t border-line text-sm space-y-1 empty:hidden">
                    {transaction.items?.map(item => (
                        <div key={item.id} className="flex flex-wrap items-center gap-x-3 gap-y-1">
                            <span className="flex-1 min-w-32">{item.name}</span>
                            <span className="text-muted">{look.categoryName(item.category_id)}</span>
                            {item.tag_ids.map(id => (
                                <span key={id} className="text-xs px-2 py-0.5 rounded-full bg-warning/20 text-ink">{look.tagLabel(id)}</span>
                            ))}
                            {look.personName(item.person_id) && (
                                <span className="text-xs px-2 py-0.5 rounded-full bg-accent-3/20 text-ink">{look.personName(item.person_id)}</span>
                            )}
                            <span className="w-24 text-right">{money(item.amount)}</span>
                        </div>
                    ))}
                    {transaction.attachments?.map(a => (
                        <button key={a.id} onClick={() => openAttachment(a)} className="block text-accent hover:underline">
                            📎 {a.filename}
                        </button>
                    ))}
                    {transaction.bank_rows?.map(row => (
                        <div key={row.id} className="flex flex-wrap items-center gap-x-3 text-ink">
                            <span className="flex-1 min-w-32">🏦 {formatDate(row.booked_on)} · {row.text}</span>
                            <span className="w-24 text-right">{money(row.amount)}</span>
                            {canEdit && (
                                <button onClick={() => onUnlinkRow(row.id)} className="text-muted hover:text-danger">
                                    {t('reconcile.unlink')}
                                </button>
                            )}
                        </div>
                    ))}
                    {/* What it became in the household inventory: for purchases, not refunds, transfers or income */}
                    {inInventory && <InventoryButton kind="transaction" id={transaction.id} />}
                    {canEdit && transaction.state && (
                        <div className="flex flex-wrap items-center gap-3 pt-1">
                            {unlinked.length > 0 && (
                                <select value="" onChange={e => e.target.value && onLinkRow(e.target.value)}
                                    aria-label={t('reconcile.linkLine')}
                                    className="p-1 rounded bg-field border border-line-strong text-ink">
                                    <option value="">{t('reconcile.linkLine')}</option>
                                    {unlinked.map(row => (
                                        <option key={row.id} value={row.id}>{formatDate(row.booked_on)} · {row.text} · {money(row.amount)}</option>
                                    ))}
                                </select>
                            )}
                            <label className="flex items-center gap-1">
                                <input type="checkbox" checked={!!transaction.receipt_expected}
                                    onChange={e => onFlag('receipt_expected', e.target.checked)} />
                                {t('reconcile.receiptExpected')}
                            </label>
                            {transaction.state.differs && (
                                <button onClick={() => onFlag('difference_accepted', true)} className="text-accent hover:underline">
                                    {t('reconcile.acceptDifference')}
                                </button>
                            )}
                        </div>
                    )}
                </div>
            )}
        </div>
    );
}
