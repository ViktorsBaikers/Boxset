// The one active Calendar clock: a single civil-boundary timer in the
// mounted controller. Midnight rollover, a selected-zone change, and a
// hidden-to-visible resume each move one generation marker; nothing
// ticks per minute, per row, or in the background. Consumers fence
// their paint on the generation (isCurrent) plus their own range, and
// a tick never writes: it only invalidates the clock-only query key.
import { SvelteDate } from 'svelte/reactivity';

export type CalendarClockTimers = {
	set: (fn: () => void, ms: number) => unknown;
	clear: (handle: unknown) => void;
};

export type CalendarClockDocument = {
	visibilityState: string;
	addEventListener: (type: 'visibilitychange', fn: () => void) => void;
	removeEventListener: (type: 'visibilitychange', fn: () => void) => void;
};

export type CalendarClockOptions = {
	zone: () => string;
	now?: () => Date;
	timers?: CalendarClockTimers;
	doc?: CalendarClockDocument | null;
	onTick?: (generation: number) => void;
};

export type CalendarClock = {
	readonly today: string;
	readonly zone: string;
	readonly generation: number;
	start: () => void;
	dispose: () => void;
	refresh: () => void;
	isCurrent: (generation: number) => boolean;
};

function zonedParts(ms: number, zone: string) {
	const parts = new Intl.DateTimeFormat('en-US', {
		timeZone: zone,
		year: 'numeric',
		month: '2-digit',
		day: '2-digit',
		hour: '2-digit',
		minute: '2-digit',
		second: '2-digit',
		hourCycle: 'h23'
	}).formatToParts(new SvelteDate(ms));
	const get = (type: string) => Number(parts.find((p) => p.type === type)?.value ?? 0);
	return {
		year: get('year'),
		month: get('month'),
		day: get('day'),
		hour: get('hour'),
		minute: get('minute'),
		second: get('second')
	};
}

export function civilTodayAt(instant: Date | number, zone: string): string {
	const ms = instant instanceof Date ? instant.getTime() : instant;
	const p = zonedParts(ms, zone);
	return `${p.year}-${String(p.month).padStart(2, '0')}-${String(p.day).padStart(2, '0')}`;
}

// Milliseconds until the next civil midnight in zone. Civil arithmetic
// only: a 23h spring day, a 25h fallback day, and a skipped date-line
// day each end at their own next midnight, never at a fixed 24h wall.
export function msUntilCivilMidnight(instant: Date | number, zone: string): number {
	const ms = instant instanceof Date ? instant.getTime() : instant;
	const p = zonedParts(ms, zone);
	const nextMidnightUTC = Date.UTC(p.year, p.month - 1, p.day + 1);
	const offsetAt = (at: number) => {
		const q = zonedParts(at, zone);
		const asUTC = Date.UTC(q.year, q.month - 1, q.day, q.hour, q.minute, q.second);
		return asUTC - Math.floor(at / 1000) * 1000;
	};
	let next = nextMidnightUTC - offsetAt(ms);
	for (let i = 0; i < 2; i++) {
		const corrected = nextMidnightUTC - offsetAt(next);
		if (corrected === next) break;
		next = corrected;
	}
	return Math.max(1, next - ms);
}

export function createCalendarClock(options: CalendarClockOptions): CalendarClock {
	const now = options.now ?? (() => new SvelteDate());
	const timers: CalendarClockTimers = options.timers ?? {
		set: (fn, ms) => setTimeout(fn, ms),
		clear: (handle) => clearTimeout(handle as number)
	};
	const doc: CalendarClockDocument | null =
		options.doc === undefined ? (typeof document === 'undefined' ? null : document) : options.doc;
	const state = $state({
		today: civilTodayAt(now().getTime(), options.zone()),
		zone: options.zone(),
		generation: 0
	});
	let timer: unknown;
	let started = false;

	const visible = () => !doc || doc.visibilityState !== 'hidden';
	function clearTimer() {
		if (timer !== undefined) {
			timers.clear(timer);
			timer = undefined;
		}
	}
	function schedule() {
		clearTimer();
		if (!started || !visible()) return;
		timer = timers.set(
			() => {
				timer = undefined;
				refresh();
			},
			msUntilCivilMidnight(now().getTime(), state.zone)
		);
	}
	function refresh() {
		const zone = options.zone();
		const today = civilTodayAt(now().getTime(), zone);
		if (zone !== state.zone || today !== state.today) {
			state.zone = zone;
			state.today = today;
			state.generation += 1;
			options.onTick?.(state.generation);
		}
		schedule();
	}
	function onVisibility() {
		if (!visible()) {
			clearTimer();
			return;
		}
		refresh();
	}
	return {
		get today() {
			return state.today;
		},
		get zone() {
			return state.zone;
		},
		get generation() {
			return state.generation;
		},
		start() {
			if (started) return;
			started = true;
			doc?.addEventListener('visibilitychange', onVisibility);
			refresh();
		},
		dispose() {
			started = false;
			clearTimer();
			doc?.removeEventListener('visibilitychange', onVisibility);
		},
		refresh,
		isCurrent: (generation) => generation === state.generation
	};
}
