// Charts (Analytics): the series colours are data, the same in every theme; the axes, grid and tooltip follow the
// theme, read from its variables (family-hub-theme) when a chart renders. Recharts sets colours as SVG attributes,
// where var() doesn't work, so the values are read here.
export const SERIES = ['#22d3ee', '#e879f9', '#818cf8', '#34d399', '#f87171', '#fbbf24', '#fb923c'];
export const INCOME = '#34d399';
export const EXPENSE = '#f87171';
export const SAVINGS = '#22d3ee';

export interface ChartTheme { grid: string; axis: string; tooltip: string; text: string; cursor: string; blur: string }

export function chartTheme(): ChartTheme {
    const style = getComputedStyle(document.documentElement);
    const value = (name: string) => style.getPropertyValue(name).trim();
    return {
        grid: value('--fh-line'), axis: value('--fh-muted'), tooltip: value('--fh-surface-strong'), text: value('--fh-ink'),
        // The highlight behind the bar under the pointer, and the tooltip's blur (its surface is translucent)
        cursor: value('--fh-hover'), blur: `blur(${value('--fh-blur-glass')})`,
    };
}
