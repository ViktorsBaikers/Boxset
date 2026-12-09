// One keyset page shape and its cursor helpers, shared by the Library and
// Activity surfaces so every page binds the same scope in its query key.
export type KeysetPage<T> = {
	items: T[];
	total: number;
	more: boolean;
};

/** The next `after` cursor of an ascending id page, or the last one seen. */
export function nextAfter<T extends { id: number }>(page: KeysetPage<T>, after: number): number {
	const last = page.items.at(-1);
	return last ? last.id : after;
}

/** A stable query key: the scope prefix plus every filter that binds the page. */
export function pageKey(
	scope: string,
	filters: Record<string, string | number | boolean>
): unknown[] {
	return [scope, ...Object.entries(filters).map(([name, value]) => `${name}:${value}`)];
}
