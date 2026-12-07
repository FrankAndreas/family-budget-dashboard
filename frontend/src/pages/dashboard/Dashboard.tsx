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
import DashboardNav from '../../components/DashboardNav';
import { areaOf, startTab, visibleAreas, type Area, type SubTab } from '../../navigation';
import StartViewSettings from '../../components/StartViewSettings';

export default function Dashboard() {
    const { t } = useTranslation();
    const { user, logout } = useAuth();
    const { users, shares, reload: reloadFamily, loaded: familyLoaded } = useFamily();
    const { splits, reload: reloadSplits } = useSplits();
    const { assets, reload: reloadAssets } = useAssets();
    // The sub-tab picked here (or by a link from the inventory); until then the person's start view (below)
    const [chosenTab, setChosenTab] = useState<SubTab | 'settings' | null>(null);
    // The sub-tab each area shows when it is opened again: the one last shown there, while the page is open
    const [lastTab, setLastTab] = useState<Partial<Record<Area, SubTab>>>({});
    // Photographing a pile of receipts into the inbox (receipt scan)
    const [scanning, setScanning] = useState(false);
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
                    setChosenTab('overview');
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
                    setChosenTab('investments');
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

    const areas = visibleAreas({ isParent, hasOtherParent });
    const visibleTabs = areas.flatMap(({ tabs }) => tabs);
    // The person's start view (design 2026-12-07)
    const start = startTab(user?.start_view, { isParent, hasOtherParent });
    // Common as start view needs the family: until it has loaded, the page waits instead of showing Accounts first
    // (issue #216)
    const deciding = !chosenTab && user?.start_view === 'common' && !familyLoaded;
    // A sub-tab that went away while open (the second parent left the hub) gives way to the start view
    const activeTab = chosenTab === 'settings' || (chosenTab && visibleTabs.includes(chosenTab)) ? chosenTab : start;
    const selectTab = (tab: SubTab | 'settings') => {
        // Both the area left and the area opened remember their sub-tab
        setLastTab(last => ({
            ...last,
            ...(activeTab !== 'settings' ? { [areaOf(activeTab)]: activeTab } : {}),
            ...(tab !== 'settings' ? { [areaOf(tab)]: tab } : {}),
        }));
        setChosenTab(tab);
        // Other tabs may have changed the family, splits or investments the forms here offer
        reloadFamily();
        reloadSplits();
        reloadAssets();
    };
    // An area not opened yet opens with the start view if it is there (also after a link from the inventory went
    // elsewhere, issue #216); one whose remembered sub-tab is gone (the second parent left) with its first one
    const lastShown = Object.fromEntries(areas.map(({ area, tabs }) => {
        const last = activeTab !== 'settings' && areaOf(activeTab) === area ? activeTab
            : lastTab[area] ?? (areaOf(start) === area ? start : undefined);
        return [area, last && tabs.includes(last) ? last : tabs[0]];
    })) as Record<Area, SubTab>;
    // The page's title names the sub-tab ("Budgets · Family Finances"), so screen readers and the browser's tabs tell them apart
    const tabName = t(`dashboard.tabs.${activeTab}`);
    const appName = t('common.appName');
    useEffect(() => {
        // Not while the start view waits for the family: it would name Accounts first
        if (!deciding) document.title = `${tabName} · ${appName}`;
    }, [tabName, appName, deciding]);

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
                        <button type="button" onClick={() => selectTab('settings')} aria-label={t('dashboard.tabs.settings')}
                            title={t('dashboard.tabs.settings')} aria-current={activeTab === 'settings' ? 'page' : undefined}
                            className={`btn-secondary shrink-0 py-1.5 sm:py-[0.6em] ${activeTab === 'settings' ? 'border-accent' : ''}`}>
                            <span aria-hidden>⚙️</span>
                        </button>
                        <button onClick={() => void logout()} className="btn-secondary shrink-0 py-1.5 sm:py-[0.6em]">
                            {t('dashboard.logout')}
                        </button>
                    </div>
                </div>
            </header>

            {!deciding && <DashboardNav areas={areas} active={activeTab} lastTab={lastShown} onSelect={selectTab} />}

            {/* Tab Content (and a failed load above it); hidden while the start view waits for the family */}
            <main hidden={deciding}>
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
                    <StartViewSettings areas={areas} />
                    <HubSettings />
                    <DataManager onDataChanged={refresh} />
                </div>
            )}
            </main>

        </div>
    );
}
