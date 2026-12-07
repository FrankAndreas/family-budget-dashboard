import { useState, useEffect } from 'react';
import { useTranslation } from 'react-i18next';
import { BarChart, Bar, PieChart, Pie, Cell, XAxis, YAxis, CartesianGrid, Tooltip, Legend, ResponsiveContainer } from 'recharts';
import api from '../api';
import { money } from '../finance';
import { chartTheme, EXPENSE, INCOME, SAVINGS, SERIES } from '../chartColors';
import { useFamily } from '../useFamily';
import ScopeSelector from './ScopeSelector';
import AskBox from './AskBox';
import { formatDayShort, formatMonthShort } from '../format';

interface Amounts { income: number; expenses: number }

// Calculated by the server for one scope and range, in Swiss time (GET /reports/summary)
interface Summary extends Amounts {
    by_category: { category_id: string; name: string; amount: number }[];
    by_child: { member_id: string; name: string; amount: number }[];
    // Receipt items (issue #56): per tag (overlapping: an item counts in each of its tags) and per person
    // set_aside: per month, for the investments with the tag
    by_tag: { tag_id: string; name: string; icon?: string | null; amount: number; set_aside: number }[];
    by_person: { person_id: string; name: string; amount: number }[];
    // The last 6 months ("2026-10") and every day of the current month ("2026-10-15")
    months: (Amounts & { month: string })[];
    days: (Amounts & { date: string })[];
}

type TimeRange = 'month' | '3months' | 'year' | 'all';

// Labels: analytics.ranges.<range> in the locale files
const TIME_RANGES: TimeRange[] = ['month', '3months', 'year', 'all'];

export default function Analytics() {
    const { t } = useTranslation();
    const [summary, setSummary] = useState<Summary | null>(null);
    const [timeRange, setTimeRange] = useState<TimeRange>('month');
    const { users, scopes } = useFamily();
    const [scopeKey, setScopeKey] = useState('');
    const activeScope = scopes.find(s => s.key === scopeKey) ?? scopes[0];
    // Whose money: a scope is one person's accounts
    const ownerId = activeScope?.userIds[0];

    useEffect(() => {
        if (!ownerId) return;
        api.get('/api/v1/reports/summary', { params: { user_id: ownerId, range: timeRange } })
            .then(res => setSummary(res.data))
            .catch(error => console.error('Failed to load analytics data', error));
    }, [ownerId, timeRange]);

    const COLORS = SERIES;
    // Axes, grid and tooltip in the person's theme
    const chart = chartTheme();
    const tooltipStyle = { backgroundColor: chart.tooltip, backdropFilter: chart.blur, border: `1px solid ${chart.grid}`, borderRadius: '8px' };

    // Spending per day of this month, up to today: days still to come aren't zero spending, they're left out
    const today = new Date();
    const todayKey = `${today.getFullYear()}-${String(today.getMonth() + 1).padStart(2, '0')}-${String(today.getDate()).padStart(2, '0')}`;
    const dailyData = (summary?.days ?? [])
        .filter(d => d.date <= todayKey)
        .map(d => ({ date: formatDayShort(d.date), expenses: d.expenses }));
    const spentSoFar = dailyData.reduce((sum, d) => sum + d.expenses, 0);
    const monthlyData = (summary?.months ?? []).map(m => ({
        month: formatMonthShort(m.month),
        income: m.income,
        expenses: m.expenses,
        savings: m.income - m.expenses
    }));
    const categoryData = (summary?.by_category ?? []).map(c => ({ name: c.name, value: c.amount }));
    // The share in the list beside the pie (labels around the pie don't fit beside it)
    const categoryTotal = categoryData.reduce((sum, c) => sum + c.value, 0);
    const categoryShare = (value: number) => `${categoryTotal ? Math.round((value / categoryTotal) * 100) : 0}%`;

    const totalIncome = summary?.income ?? 0;
    const totalExpenses = summary?.expenses ?? 0;
    const rangeLabel = t(`analytics.ranges.${timeRange}`);
    const netSavings = totalIncome - totalExpenses;

    // Expenses tagged with a dependent child, per child
    const childCosts = (summary?.by_child ?? []).map(child => ({ name: child.name, value: child.amount }));

    return (
        <div className="space-y-6">
            {/* Scope and time range, right above the cards they change */}
            <div className="flex flex-wrap items-center gap-3">
                <span className="text-sm text-muted">{t('analytics.showing')}</span>
                <ScopeSelector scopes={scopes} value={activeScope?.key ?? ''} onChange={setScopeKey} />
                <select
                    value={timeRange}
                    onChange={(e) => setTimeRange(e.target.value as TimeRange)}
                    className="p-2 rounded bg-field border border-line-strong text-ink"
                    aria-label={t('analytics.timeRange')}
                >
                    {TIME_RANGES.map(range => (
                        <option key={range} value={range}>{t(`analytics.ranges.${range}`)}</option>
                    ))}
                </select>
            </div>

            {/* Only once the family has loaded: a new key would start it over and lose the question (issue #217) */}
            {ownerId && <AskBox key={ownerId} ownerId={ownerId} />}

            {/* Summary Cards */}
            <div className="grid grid-cols-1 md:grid-cols-3 gap-4">
                <div className="glass-card p-6">
                    <h2 className="text-success text-sm font-semibold mb-2">{t('analytics.income', { range: rangeLabel })}</h2>
                    <p className="text-3xl font-bold">{money(totalIncome)}</p>
                </div>
                <div className="glass-card p-6">
                    <h2 className="text-danger text-sm font-semibold mb-2">{t('analytics.expenses', { range: rangeLabel })}</h2>
                    <p className="text-3xl font-bold">{money(totalExpenses)}</p>
                </div>
                <div className="glass-card p-6">
                    <h2 className={`${netSavings >= 0 ? 'text-accent' : 'text-danger'} text-sm font-semibold mb-2`}>
                        {t(netSavings >= 0 ? 'analytics.netSavings' : 'analytics.netDeficit', { range: rangeLabel })}
                    </h2>
                    <p className="text-3xl font-bold">{money(Math.abs(netSavings))}</p>
                </div>
            </div>

            {/* Monthly Comparison */}
            <div className="glass-card p-6">
                <h2 className="text-xl font-bold mb-4">{t('analytics.comparison')}</h2>
                {/* The bars for the eye; the same numbers as a table for screen readers (the bars' values show only on
                    hover). Accessibility review 2026-11-08 */}
                <div aria-hidden="true">
                <ResponsiveContainer width="100%" height={300}>
                    <BarChart data={monthlyData} accessibilityLayer={false}>
                        <CartesianGrid strokeDasharray="3 3" stroke={chart.grid} />
                        <XAxis dataKey="month" stroke={chart.axis} />
                        <YAxis stroke={chart.axis} />
                        <Tooltip
                            formatter={(value) => money(Number(value))}
                            contentStyle={tooltipStyle}
                            itemStyle={{ color: chart.text }}
                            labelStyle={{ color: chart.text }}
                        />
                        {/* The names in the theme's ink: the series' colours are too light for text on white */}
                        <Legend formatter={(value) => <span style={{ color: chart.text }}>{value}</span>} />
                        <Bar dataKey="income" fill={INCOME} name={t('analytics.incomeSeries')} />
                        <Bar dataKey="expenses" fill={EXPENSE} name={t('analytics.expensesSeries')} />
                        <Bar dataKey="savings" fill={SAVINGS} name={t('analytics.savingsSeries')} />
                    </BarChart>
                </ResponsiveContainer>
                </div>
                <table className="sr-only">
                    <caption>{t('analytics.comparison')}</caption>
                    <thead>
                        <tr>
                            <th scope="col">{t('analytics.month')}</th>
                            <th scope="col">{t('analytics.incomeSeries')}</th>
                            <th scope="col">{t('analytics.expensesSeries')}</th>
                            <th scope="col">{t('analytics.savingsSeries')}</th>
                        </tr>
                    </thead>
                    <tbody>
                        {monthlyData.map(m => (
                            <tr key={m.month}>
                                <th scope="row">{m.month}</th>
                                <td>{money(m.income)}</td>
                                <td>{money(m.expenses)}</td>
                                <td>{money(m.savings)}</td>
                            </tr>
                        ))}
                    </tbody>
                </table>
            </div>

            {/* Spending per day: separate amounts, so bars (a curve would invent values between the days); one series,
                named by the title, no legend. Income is in the 6-month comparison: one salary would dwarf every day */}
            <div className="glass-card p-6" data-testid="daily-spending">
                <div className="flex flex-wrap justify-between items-baseline gap-x-4 mb-4">
                    <h2 className="text-xl font-bold">{t('analytics.dailyTrend')}</h2>
                    <p className="text-muted">{t('analytics.spentSoFar', { amount: money(spentSoFar) })}</p>
                </div>
                <div aria-hidden="true">
                <ResponsiveContainer width="100%" height={260}>
                    <BarChart data={dailyData} accessibilityLayer={false}>
                        <CartesianGrid strokeDasharray="3 3" stroke={chart.grid} vertical={false} />
                        <XAxis dataKey="date" stroke={chart.axis} />
                        <YAxis stroke={chart.axis} />
                        <Tooltip
                            formatter={(value) => money(Number(value))}
                            cursor={{ fill: chart.cursor }}
                            contentStyle={tooltipStyle}
                            itemStyle={{ color: chart.text }}
                            labelStyle={{ color: chart.text }}
                        />
                        <Bar dataKey="expenses" fill={EXPENSE} radius={[4, 4, 0, 0]} maxBarSize={28} name={t('analytics.expensesSeries')} />
                    </BarChart>
                </ResponsiveContainer>
                </div>
                <table className="sr-only">
                    <caption>{t('analytics.dailyTrend')}</caption>
                    <thead>
                        <tr>
                            <th scope="col">{t('analytics.day')}</th>
                            <th scope="col">{t('analytics.expensesSeries')}</th>
                        </tr>
                    </thead>
                    <tbody>
                        {dailyData.map(d => (
                            <tr key={d.date}>
                                <th scope="row">{d.date}</th>
                                <td>{money(d.expenses)}</td>
                            </tr>
                        ))}
                    </tbody>
                </table>
            </div>

            {/* Costs per dependent child */}
            {users.find(u => u.id === activeScope?.userIds[0])?.role === 'PARENT' && childCosts.length > 0 && (
                <div className="glass-card p-6">
                    <h2 className="text-xl font-bold mb-1">{t('analytics.costsPerChild', { range: rangeLabel })}</h2>
                    <p className="text-sm text-muted mb-4">{t('analytics.costsPerChildIntro')}</p>
                    <div className="space-y-2">
                        {childCosts.map(child => (
                            <div key={child.name} className="flex items-center justify-between p-2 bg-surface rounded">
                                <span>{child.name}</span>
                                <span className="font-bold">{money(child.value)}</span>
                            </div>
                        ))}
                    </div>
                </div>
            )}

            {/* Spending by tag (receipt items, bookings for an investment with the tag) and what its investments set aside; a list without a sum, since an item with several tags counts in each */}
            {(summary?.by_tag.length ?? 0) > 0 && (
                <div className="glass-card p-6">
                    <h2 className="text-xl font-bold mb-1">{t('analytics.byTag', { range: rangeLabel })}</h2>
                    <p className="text-sm text-muted mb-4">{t('analytics.tagsOverlap')}</p>
                    <div className="space-y-2">
                        {summary!.by_tag.map(tag => (
                            <div key={tag.tag_id} data-tag-row className="flex items-center justify-between gap-3 p-2 bg-surface rounded">
                                <span>{tag.icon ? `${tag.icon} ` : ''}{tag.name}</span>
                                <span className="text-right">
                                    <span className="font-bold">{money(tag.amount)}</span>
                                    {tag.set_aside > 0 && (
                                        <span className="block text-xs text-muted">{t('analytics.setAside', { amount: money(tag.set_aside) })}</span>
                                    )}
                                </span>
                            </div>
                        ))}
                    </div>
                </div>
            )}

            {(summary?.by_person.length ?? 0) > 0 && (
                <div className="glass-card p-6">
                    <h2 className="text-xl font-bold mb-1">{t('analytics.byPerson', { range: rangeLabel })}</h2>
                    <p className="text-sm text-muted mb-4">{t('analytics.byPersonIntro')}</p>
                    <div className="space-y-2">
                        {summary!.by_person.map(person => (
                            <div key={person.person_id} className="flex items-center justify-between p-2 bg-surface rounded">
                                <span>{person.name}</span>
                                <span className="font-bold">{money(person.amount)}</span>
                            </div>
                        ))}
                    </div>
                </div>
            )}

            {/* Category Breakdown */}
            <div className="glass-card p-6">
                <h2 className="text-xl font-bold mb-4">{t('analytics.byCategory', { range: rangeLabel })}</h2>
                {categoryData.length > 0 ? (
                    <div className="flex flex-col md:flex-row items-center gap-8">
                        {/* A fixed width for the pie, so the list beside it has room for its amounts. The list says the
                            same to screen readers */}
                        <div aria-hidden="true" className="w-full md:w-80 shrink-0">
                            <ResponsiveContainer width="100%" height={300}>
                                <PieChart accessibilityLayer={false}>
                                    <Pie
                                        data={categoryData}
                                        cx="50%"
                                        cy="50%"
                                        outerRadius={100}
                                        fill={SERIES[0]}
                                        dataKey="value"
                                        // Not a Tab stop: hidden from screen readers, the list beside it says the same
                                        rootTabIndex={-1}
                                    >
                                        {categoryData.map((_, index) => (
                                            <Cell key={`cell-${index}`} fill={COLORS[index % COLORS.length]} />
                                        ))}
                                    </Pie>
                                    <Tooltip
                                formatter={(value) => money(Number(value))}
                                        contentStyle={tooltipStyle}
                            itemStyle={{ color: chart.text }}
                                    />
                                </PieChart>
                            </ResponsiveContainer>
                        </div>
                        <div className="flex-1 min-w-0 w-full space-y-2">
                            {categoryData.map((cat, index) => (
                                <div key={cat.name} className="flex items-center justify-between p-2 bg-surface rounded">
                                    <div className="flex items-center gap-2">
                                        <div
                                            className="w-4 h-4 rounded"
                                            style={{ backgroundColor: COLORS[index % COLORS.length] }}
                                        />
                                        <span>{cat.name}</span>
                                        <span className="text-sm text-muted">· {categoryShare(cat.value)}</span>
                                    </div>
                                    <span className="font-bold whitespace-nowrap">{money(cat.value)}</span>
                                </div>
                            ))}
                        </div>
                    </div>
                ) : (
                    <p className="text-muted text-center py-8">{t('analytics.noData')}</p>
                )}
            </div>
        </div>
    );
}
