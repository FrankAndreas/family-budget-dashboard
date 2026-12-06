import { useAuth } from '../../AuthContext';
import { useState, useEffect, useRef } from 'react';
import { useTranslation } from 'react-i18next';
import api, { errorMessage, errorStatus, fetchAllTransactions } from '../../api';
import { clearDeepLink, fetchTransaction, readDeepLink } from '../../inventory';
import BudgetManager from '../../components/BudgetManager';
import Analytics from '../../components/Analytics';
import DataManager from '../../components/DataManager';
import FamilyManager from '../../components/FamilyManager';
import CategoryManager from '../../components/CategoryManager';
import TagManager from '../../components/TagManager';
import RuleSettings from '../../components/RuleSettings';
import ShareSettings from '../../components/ShareSettings';
import HubSettings from '../../components/HubSettings';
import CommonBudget from '../../components/CommonBudget';
import Investments from '../../components/Investments';
import YearlyBills from '../../components/YearlyBills';
import MonthCheck from '../../components/MonthCheck';
import Wishes from '../../components/Wishes';
import { useAssets, useSplits } from '../../finance';
import type { Account, Category, Transaction } from '../../accounts';
import AccountCards from '../../components/AccountCards';
import MonthSummary from '../../components/MonthSummary';
import Transactions from '../../components/Transactions';
import Inbox from '../../components/Inbox';
import { useReceiptReading } from '../../receipts';
import { useFamily } from '../../useFamily';
import { accessTo, canWrite, dependents } from '../../family';

export default function Dashboard() {
    const { t } = useTranslation();
    const { user, logout } = useAuth();
    const { users, shares, reload: reloadFamily } = useFamily();
    const { splits, reload: reloadSplits } = useSplits();
    const { assets, reload: reloadAssets } = useAssets();
    const [activeTab, setActiveTab] = useState('overview');
    // Photographing a pile of receipts into the inbox (receipt scan)
    const [scanning, setScanning] = useState(false);
    // On a phone the tab row doesn't fit: a fade with an arrow at its end shows there are more tabs
    const tabRow = useRef<HTMLDivElement>(null);
    const [moreTabs, setMoreTabs] = useState(false);
    const updateMoreTabs = () => {
        const row = tabRow.current;
        setMoreTabs(!!row && row.scrollLeft + row.clientWidth < row.scrollWidth - 4);
    };
    useEffect(() => {
        updateMoreTabs();
        window.addEventListener('resize', updateMoreTabs);
        return () => window.removeEventListener('resize', updateMoreTabs);
    }, [user?.role]);
    const [accounts, setAccounts] = useState<Account[]>([]);
    const [categories, setCategories] = useState<Category[]>([]);
    const [selectedAccount, setSelectedAccount] = useState<string | null>(null);
    const [transactions, setTransactions] = useState<Transaction[]>([]);
    const [error, setError] = useState('');
    // Bumped after any change to load accounts and the selected account's transactions again
    const [dataVersion, setDataVersion] = useState(0);
    const refresh = () => setDataVersion(v => v + 1);
    const aiEnabled = useReceiptReading();

    // A link from the household inventory (/?booking=<id> or /?asset=<id>): read once, then taken off the address
    const [deepLink] = useState(readDeepLink);
    const [openBookingId, setOpenBookingId] = useState<string | null>(null);
    const [focusAssetId, setFocusAssetId] = useState<string | null>(null);
    const isParentUser = user?.role === 'PARENT';
    const followed = useRef(false);
    useEffect(() => {
        if (followed.current) return;
        followed.current = true;
        clearDeepLink();
        const { booking, asset } = deepLink;
        if (booking) {
            fetchTransaction<Transaction & { account_id: string }>(booking)
                .then(found => {
                    setActiveTab('overview');
                    setSelectedAccount(found.account_id);
                    setOpenBookingId(found.id);
                })
                .catch(error => setError([403, 404].includes(errorStatus(error) ?? 0)
                    ? t('inventory.bookingNotFound') : errorMessage(error, t('dashboard.loadTransactionsFailed'))));
        } else if (asset) {
            // Only parents have investments; the same answer as for one that isn't there
            const notFound = () => setError(t('inventory.assetNotFound'));
            if (!isParentUser) {
                notFound();
                return;
            }
            api.get(`/api/v1/assets/${encodeURIComponent(asset)}`)
                .then(() => {
                    setActiveTab('investments');
                    setFocusAssetId(asset);
                })
                .catch(error => {
                    const status = errorStatus(error);
                    setError(status === 404 || status === 403 ? t('inventory.assetNotFound') : errorMessage(error, t('investments.loadFailed')));
                });
        }
    }, [deepLink, isParentUser, t]);

    useEffect(() => {
        api.get('/api/v1/categories')
            .then(response => setCategories(response.data))
            .catch(error => {
                console.error('Failed to load categories', error);
                setError(errorMessage(error, t('dashboard.loadCategoriesFailed')));
            });
    }, [t]);

    useEffect(() => {
        api.get('/api/v1/accounts')
            .then(response => {
                const loaded: Account[] = response.data;
                setAccounts(loaded);
                // Keep the selection if that account still exists, otherwise pick the first one
                setSelectedAccount(prev =>
                    prev && loaded.some(a => a.id === prev) ? prev : loaded[0]?.id ?? null
                );
            })
            .catch(error => {
                console.error('Failed to load accounts', error);
                setError(errorMessage(error, t('dashboard.loadAccountsFailed')));
            });
    }, [dataVersion, t]);

    // The account whose bookings are loaded: another one shows its newest bookings while the older ones still load;
    // after a change the list stays as it was until every page is there (performance review 2026-11-08)
    const loadedAccount = useRef<string | null>(null);
    useEffect(() => {
        if (!selectedAccount) return;
        let gone = false;
        const switched = loadedAccount.current !== selectedAccount;
        const show = (bookings: Transaction[]) => {
            if (gone) return;
            loadedAccount.current = selectedAccount;
            setTransactions(bookings);
        };
        fetchAllTransactions<Transaction>(selectedAccount, switched ? show : undefined)
            .then(show)
            .catch(error => {
                if (gone) return;
                console.error('Failed to load transactions', error);
                setError(errorMessage(error, t('dashboard.loadTransactionsFailed')));
            });
        return () => { gone = true; };
    }, [selectedAccount, dataVersion, t]);

    const ownerOf = (account: Account) => users.find(u => u.id === account.user_id);
    const canEdit = (account: Account) => !!user && canWrite(accessTo(user, account.user_id, users, shares));
    const selectedAccountObj = accounts.find(a => a.id === selectedAccount);
    // A deleted account's transactions stay loaded until another one is selected; don't show them
    const shownTransactions = selectedAccountObj ? transactions : [];
    const isParent = user?.role === 'PARENT';
    // Sharing costs needs a second parent; until the hub gives one this app, the Common tab would be empty
    const hasOtherParent = users.some(u => u.role === 'PARENT' && u.id !== user?.id && u.is_active !== false);

    const tabs = [
        'overview', 'budgets', ...(isParent && hasOtherParent ? ['common'] as const : []), ...(isParent ? ['investments', 'bills'] as const : []), 'wishes', 'analytics', 'settings',
    ] as const;
    type Tab = typeof tabs[number];
    const selectTab = (tab: Tab) => {
        setActiveTab(tab);
        setMoreOpen(false);
        // Other tabs may have changed the family, splits or investments the forms here offer
        reloadFamily();
        reloadSplits();
        reloadAssets();
    };
    // Phone: a bar at the bottom with the main tabs; with more than five, the rest behind "More"
    const [moreOpen, setMoreOpen] = useState(false);
    const main: Tab[] = tabs.length <= 5 ? [...tabs] : tabs.filter(tab => ['overview', 'budgets', 'analytics', 'wishes'].includes(tab));
    const rest = tabs.filter(tab => !main.includes(tab));
    // "🏦 Accounts" → the icon above, the name below
    const split = (tab: Tab) => {
        const [icon, ...name] = t(`dashboard.tabs.${tab}`).split(' ');
        return { icon, name: name.join(' ') };
    };
    // The tab's title names the tab ("Budgets · Family Budget"), so screen readers and the list of tabs tell them apart
    const tabName = split(activeTab as Tab).name;
    const appName = t('common.appName');
    useEffect(() => {
        document.title = `${tabName} · ${appName}`;
    }, [tabName, appName]);

    return (
        <div className="min-h-screen p-3 pb-24 sm:p-6">
            {/* Header: on a phone one line (name, who you are, Logout); from tablet width the greeting below the name */}
            <header className="glass-card px-4 py-3 sm:p-6 mb-4 sm:mb-6">
                <div className="flex justify-between items-center gap-3">
                    <div className="shrink-0 sm:shrink sm:min-w-0">
                        <h1 className="text-xl sm:text-3xl font-bold whitespace-nowrap bg-gradient-to-r from-accent to-accent-2 bg-clip-text text-transparent">
                            {t('common.appName')}
                        </h1>
                        <p className="hidden sm:block text-muted mt-1">
                            {t('dashboard.welcome', { name: user?.username, role: user ? t(`common.roles.${user.role}`) : '' })}
                        </p>
                    </div>
                    <div className="flex items-center justify-end gap-3 min-w-0">
                        <span className="sm:hidden text-sm text-muted truncate" data-testid="who">
                            {user?.username} ({user ? t(`common.roles.${user.role}`) : ''})
                        </span>
                        <button onClick={() => void logout()} className="btn-secondary shrink-0 py-1.5 sm:py-[0.6em]">
                            {t('dashboard.logout')}
                        </button>
                    </div>
                </div>
            </header>

            {/* Tab Navigation */}
            {/* From tablet width up: the tab row at the top */}
            <nav aria-label={t('dashboard.tabsLabel')} className="hidden sm:block glass-card p-2 mb-4 sm:mb-6 relative">
                <div ref={tabRow} onScroll={updateMoreTabs} className="flex gap-2 overflow-x-auto">
                    {tabs.map(tab => (
                        <button
                            key={tab}
                            type="button"
                            // The tab shown: said to screen readers, not only by its colour and border
                            aria-current={activeTab === tab ? 'page' : undefined}
                            onClick={event => {
                                event.currentTarget.scrollIntoView({ block: 'nearest', inline: 'nearest', behavior: 'smooth' });
                                selectTab(tab);
                            }}
                            className={`flex-1 whitespace-nowrap py-2 px-3 sm:py-3 sm:px-4 rounded-lg font-semibold transition-all ${activeTab === tab
                                ? 'bg-accent/20 text-ink border-2 border-accent'
                                : 'text-muted hover:bg-surface'
                                }`}
                        >
                            {t(`dashboard.tabs.${tab}`)}
                        </button>
                    ))}
                </div>
                {moreTabs && (
                    <button type="button" aria-label={t('dashboard.moreTabs')}
                        onClick={() => tabRow.current?.scrollBy({ left: tabRow.current.clientWidth * 0.8, behavior: 'smooth' })}
                        className="absolute right-0 inset-y-0 w-12 rounded-r-2xl flex items-center justify-end pr-2 text-2xl text-ink bg-gradient-to-l from-page via-page/80 to-transparent">
                        ›
                    </button>
                )}
            </nav>

            {/* Tab Content (and a failed load above it) */}
            <main>
            {error && (
                <div role="alert" className="mb-6 p-4 bg-danger/20 border border-danger/50 rounded-lg text-ink flex justify-between items-center">
                    <span>{error}</span>
                    <button onClick={() => setError('')} className="text-ink" aria-label={t('common.dismissError')}>✕</button>
                </div>
            )}
            {activeTab === 'overview' && (
                <div className="space-y-6">
                    {/* Receipt mails forwarded by the family, for parents to release (issue #57) */}
                    {isParent && (
                        <Inbox
                            accounts={accounts.filter(canEdit)}
                            categories={categories.filter(c => c.type === 'EXPENSE')}
                            people={users.filter(u => u.is_active !== false)}
                            aiEnabled={aiEnabled}
                            version={dataVersion}
                            onBooked={refresh}
                            scanning={scanning}
                            onScan={() => setScanning(true)}
                            onScanDone={() => { setScanning(false); refresh(); }}
                        />
                    )}
                    {/* Your own money; accounts others shared with you are listed but not added up */}
                    <MonthSummary
                        balance={accounts.filter(a => a.user_id === user?.id).reduce((sum, a) => sum + a.balance, 0)}
                        version={dataVersion}
                    />
                    <AccountCards
                        accounts={accounts}
                        selectedAccount={selectedAccount}
                        onSelect={setSelectedAccount}
                        ownerOf={ownerOf}
                        canEdit={canEdit}
                        onChanged={refresh}
                        onDeleted={(accountId) => {
                            // Don't load the deleted account's transactions; the next account gets selected
                            if (accountId === selectedAccount) setSelectedAccount(null);
                            refresh();
                        }}
                        onError={setError}
                    />

                    {/* Clearing accounts (Migros, ...) should end every month at 0 */}
                    <MonthCheck
                        accounts={accounts.filter(a => a.type === 'CLEARING')}
                        canBook={canEdit}
                        version={dataVersion}
                        onBooked={refresh}
                    />

                    {selectedAccountObj && (
                        <Transactions
                            account={selectedAccountObj}
                            transactions={shownTransactions}
                            categories={categories}
                            canEdit={canEdit(selectedAccountObj)}
                            ownerName={ownerOf(selectedAccountObj)?.username}
                            isParentAccount={ownerOf(selectedAccountObj)?.role === 'PARENT'}
                            isParent={isParent}
                            children={dependents(users)}
                            people={users.filter(u => u.is_active !== false)}
                            splits={splits}
                            assets={assets}
                            openBookingId={openBookingId}
                            onBookingOpened={() => setOpenBookingId(null)}
                            onChanged={refresh}
                            onError={setError}
                        />
                    )}
                </div>
            )}

            {activeTab === 'budgets' && <BudgetManager />}
            {activeTab === 'common' && <CommonBudget />}
            {activeTab === 'investments' && <Investments focusId={focusAssetId} />}
            {activeTab === 'bills' && <YearlyBills />}
            {activeTab === 'wishes' && <Wishes />}
            {activeTab === 'analytics' && <Analytics />}
            {activeTab === 'settings' && (
                <div className="space-y-6">
                    {user?.role === 'PARENT' && <FamilyManager />}
                    {user?.role === 'PARENT' && <CategoryManager />}
                    {user?.role === 'PARENT' && <TagManager />}
                    {/* Which category an imported booking or receipt article gets: next to the categories */}
                    {user?.role === 'PARENT' && <RuleSettings version={dataVersion} />}
                    <ShareSettings />
                    <HubSettings />
                    <DataManager onDataChanged={refresh} />
                </div>
            )}
            </main>

            {/* Phone: the tabs at the bottom, in reach of the thumb */}
            <nav aria-label={t('dashboard.tabsLabel')}
                className="sm:hidden fixed bottom-0 inset-x-0 z-40 bg-surface-strong backdrop-blur border-t border-line pb-[env(safe-area-inset-bottom)]">
                {moreOpen && (
                    <>
                        <button type="button" aria-label={t('common.close')} onClick={() => setMoreOpen(false)}
                            className="fixed inset-0 -z-10 bg-page/40 cursor-default" />
                        <div className="absolute bottom-full inset-x-0 p-2 bg-surface-strong backdrop-blur-glass border-t border-line grid gap-1">
                            {rest.map(tab => (
                                <button key={tab} type="button" onClick={() => selectTab(tab)}
                                    aria-current={activeTab === tab ? 'page' : undefined}
                                    className={`text-left px-4 py-3 rounded-lg font-semibold ${activeTab === tab ? 'bg-accent/20 text-ink' : 'text-ink hover:bg-surface-strong'}`}>
                                    {t(`dashboard.tabs.${tab}`)}
                                </button>
                            ))}
                        </div>
                    </>
                )}
                <div className="flex">
                    {main.map(tab => (
                        <button key={tab} type="button" onClick={() => selectTab(tab)} aria-label={t(`dashboard.tabs.${tab}`)}
                            aria-current={activeTab === tab ? 'page' : undefined}
                            className={`flex-1 flex flex-col items-center py-2 min-h-14 ${activeTab === tab ? 'text-accent' : 'text-muted'}`}>
                            <span className="text-xl leading-none" aria-hidden>{split(tab).icon}</span>
                            <span className="text-[11px] mt-1 font-semibold" aria-hidden>{split(tab).name}</span>
                        </button>
                    ))}
                    {rest.length > 0 && (
                        <button type="button" onClick={() => setMoreOpen(!moreOpen)} aria-label={t('dashboard.moreTabs')}
                            aria-expanded={moreOpen}
                            className={`flex-1 flex flex-col items-center py-2 min-h-14 ${rest.includes(activeTab as Tab) || moreOpen ? 'text-accent' : 'text-muted'}`}>
                            <span className="text-xl leading-none" aria-hidden>☰</span>
                            <span className="text-[11px] mt-1 font-semibold" aria-hidden>{t('dashboard.moreTabsShort')}</span>
                        </button>
                    )}
                </div>
            </nav>
        </div>
    );
}
