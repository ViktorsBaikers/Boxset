// Settings navigation metadata: group/page/section names and familiar or
// renamed search terms only. Search never looks at stored values, so no
// private setting can leak through a query. Aliases are index terms, not
// prose; every displayed label still comes from a Paraglide message.
export type SettingsEntry = {
	id: string;
	href: string | null;
	aliases: string[];
};

// The eight settings groups, in order. Lists has no live page yet: its entry
// stays visible with no link rather than pointing at an unrelated surface.
export const SETTINGS_GROUPS: SettingsEntry[] = [
	{
		id: 'libraries',
		href: '/settings/files',
		aliases: [
			'library',
			'folders',
			'folder',
			'roots',
			'root',
			'existing media',
			'media folders',
			'files',
			'disk',
			'storage'
		]
	},
	{
		id: 'quality',
		href: '/settings#settings-quality',
		aliases: ['profiles', 'quality profiles', 'cutoff', 'custom formats']
	},
	{
		id: 'sources',
		href: '/settings#settings-sources',
		aliases: [
			'indexers',
			'indexer',
			'metadata',
			'providers',
			'acquisition',
			'torznab',
			'newznab',
			'rss'
		]
	},
	{
		id: 'downloaders',
		href: '/settings#settings-downloaders',
		aliases: [
			'download clients',
			'clients',
			'qbittorrent',
			'sabnzbd',
			'downloads',
			'download path',
			'mapping',
			'handling'
		]
	},
	{ id: 'lists', href: null, aliases: ['playlists', 'watchlists', 'collections'] },
	{
		id: 'connections',
		href: '/settings/connections',
		aliases: ['media server', 'media servers', 'servers']
	},
	{
		id: 'users-access',
		href: '/settings/accounts',
		aliases: ['accounts', 'users', 'access', 'household', 'members']
	},
	{
		id: 'general',
		href: '/settings/system',
		aliases: ['system', 'system settings', 'general settings', 'artwork cache', 'cache']
	}
];

// Live settings subroutes and sections on the settings page. Linking them
// from the navigation keeps every existing surface reachable; none is
// removed or orphaned by the group list above.
export const SETTINGS_PAGES: SettingsEntry[] = [
	{
		id: 'naming',
		href: '/settings#settings-naming',
		aliases: ['naming', 'file names', 'renaming']
	},
	{
		id: 'sign-in-provider',
		href: '/settings#settings-identity',
		aliases: ['identity', 'sign-in', 'sign in provider', 'sso', 'oidc']
	},
	{ id: 'acquisition', href: '/settings/acquisition', aliases: ['acquisition', 'handling'] },
	{
		id: 'files',
		href: '/settings/files',
		aliases: ['existing media', 'folder diagnosis', 'folders', 'roots']
	},
	{ id: 'system', href: '/settings/system', aliases: ['artwork cache', 'cache', 'system'] },
	{
		id: 'identity',
		href: '/settings/identity',
		aliases: ['identity links', 'sign-in', 'sso', 'oidc']
	},
	{ id: 'interop', href: '/settings/interop', aliases: ['import', 'sync', 'another boxset'] },
	{ id: 'keys', href: '/settings/keys', aliases: ['api keys', 'terminal keys', 'tokens'] },
	{ id: 'requests', href: '/settings/requests', aliases: ['request policy', 'request limits'] }
];

const MAX_QUERY_LENGTH = 64;

// Bounded metadata match: the query is trimmed, collapsed and capped before
// it is compared with the entry's label and aliases. Stored values are
// never part of the haystack.
export function matchesSettingsQuery(query: string, label: string, aliases: string[]): boolean {
	const needle = query.trim().toLowerCase().replace(/\s+/g, ' ').slice(0, MAX_QUERY_LENGTH);
	if (!needle) return true;
	const haystack = [label, ...aliases].join(' ').toLowerCase();
	return haystack.includes(needle);
}
