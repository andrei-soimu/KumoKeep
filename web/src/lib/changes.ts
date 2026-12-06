// One stream of change notices per tab, shared by everything that follows
// changes (the sidebar, the open page): each stream holds a connection, and
// browsers allow only six per site over HTTP/1.1.

let source: EventSource | null = null;
const listeners = new Set<() => void>();

/**
 * Calls fn a moment (ms) after the user's files change, once for a burst of
 * changes. Returns a function that stops it.
 */
export function onChange(fn: () => void, ms: number): () => void {
	let timer: ReturnType<typeof setTimeout> | undefined;
	const listener = () => {
		clearTimeout(timer);
		timer = setTimeout(fn, ms);
	};
	listeners.add(listener);
	if (!source) {
		source = new EventSource('/api/v1/sync/events');
		source.addEventListener('change', () => {
			for (const l of listeners) l();
		});
	}
	return () => {
		clearTimeout(timer);
		listeners.delete(listener);
		if (!listeners.size) {
			source?.close();
			source = null;
		}
	};
}
