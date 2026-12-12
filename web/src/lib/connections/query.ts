// The connections projection's read seam: the settings surface loads
// through this one function under the one query key a committed
// connections frame invalidates, so a live update and a remount ask for
// the same projection.
import { connections, type Connection } from '../api';

export const connectionsQueryKey = ['settings-connections'] as const;

export function loadConnections(signal?: AbortSignal): Promise<Connection[]> {
	return connections(signal);
}
