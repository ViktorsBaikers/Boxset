// Where keyboard focus lands after the row it held leaves the window: the
// same surviving row, else the next surviving row in the previous order,
// else the previous one, else the list's named control. Never the body.

export type FocusTarget = { kind: 'id' | 'next' | 'previous'; id: number } | { kind: 'control' };

export function resolveFocusTarget(
	previousIds: readonly number[],
	focusedId: number,
	nextIds: readonly number[]
): FocusTarget {
	if (nextIds.includes(focusedId)) return { kind: 'id', id: focusedId };
	const index = previousIds.indexOf(focusedId);
	if (index === -1) return { kind: 'control' };
	const surviving = new Set(nextIds);
	for (let at = index + 1; at < previousIds.length; at += 1) {
		if (surviving.has(previousIds[at])) return { kind: 'next', id: previousIds[at] };
	}
	for (let at = index - 1; at >= 0; at -= 1) {
		if (surviving.has(previousIds[at])) return { kind: 'previous', id: previousIds[at] };
	}
	return { kind: 'control' };
}
