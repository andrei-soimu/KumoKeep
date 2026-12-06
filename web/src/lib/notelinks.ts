// Links between notes: the keys the server resolves (server/internal/notes/
// links.go, which documents the rules; mobile/lib/notes/links.dart is the
// same). "name:plan" for [[Plan]], "path:work/plan" for [[Work/Plan]] and
// Markdown links to Plan.md files.

const noteExt = /\.(md|markdown)$/i;
const scheme = /^[a-z][a-z0-9+.-]*:/i;

function withoutExt(p: string): string {
	return p.replace(noteExt, '');
}

/** "a/./b/../c" → "a/c"; null if it climbs out of the top. */
function clean(p: string): string | null {
	const out: string[] = [];
	for (const part of p.split('/')) {
		if (part === '' || part === '.') continue;
		if (part === '..') {
			if (!out.length) return null;
			out.pop();
		} else out.push(part);
	}
	return out.join('/');
}

/** The key of a wiki link's target: "Plan", "Work/Plan#Goals". */
export function wikiKey(target: string): string {
	const t = target.split('#')[0].trim();
	if (!t) return '';
	if (t.includes('/')) {
		// Leading ".." can't climb above the top: as Go's path.Clean("/"+t).
		const parts: string[] = [];
		for (const part of t.split('/')) {
			if (part === '' || part === '.') continue;
			if (part === '..') parts.pop();
			else parts.push(part);
		}
		const p = parts.join('/');
		return p ? `path:${withoutExt(p).toLowerCase()}` : '';
	}
	return `name:${withoutExt(t).toLowerCase()}`;
}

/**
 * Where a Markdown link from the note at rel ("Work/Ideas.md") points, from
 * the top of Notes without the extension ("/Work/Plan"); '' if it isn't to
 * a note.
 */
export function hrefPath(href: string, rel: string): string {
	if (!href || scheme.test(href) || href.startsWith('#') || href.startsWith('//')) return '';
	let h = href.split('#')[0].split('?')[0];
	try {
		h = decodeURIComponent(h);
	} catch {
		/* not encoded */
	}
	if (!noteExt.test(h)) return '';
	const dir = rel.includes('/') ? rel.slice(0, rel.lastIndexOf('/')) : '';
	const p = h.startsWith('/') ? clean(h) : clean(dir ? `${dir}/${h}` : h);
	return p ? `/${withoutExt(p)}` : '';
}

/** The key of a Markdown link from the note at rel; '' if it isn't to a note. */
export function hrefKey(href: string, rel: string): string {
	const p = hrefPath(href, rel);
	return p ? `path:${p.slice(1).toLowerCase()}` : '';
}

/**
 * Where a new note for a link that points nowhere goes: a target with a "/"
 * is a path from the top of Notes, else a title in the linking note's
 * notebook.
 */
export function newNoteFor(target: string, notebook: string): { notebook: string; title: string } {
	const t = withoutExt(target.split('#')[0].trim());
	if (!t.includes('/')) return { notebook, title: t };
	const parts = t.split('/').filter((p) => p && p !== '.');
	const title = parts.pop() ?? t;
	return { notebook: parts.join('/'), title };
}

type NoteRef = { id: string; title: string; path: string; notebook: string };

function baseName(p: string): string {
	return withoutExt(p.slice(p.lastIndexOf('/') + 1));
}

/** The note a "name:" key finds from notebook, by the server's rule. */
export function resolveName(name: string, notebook: string, all: NoteRef[]): NoteRef | undefined {
	const rank = (n: NoteRef): [number, number, string] => [
		n.notebook.toLowerCase() === notebook.toLowerCase() ? 0 : 1,
		n.path.split('/').length,
		n.path
	];
	let best: NoteRef | undefined;
	for (const n of all) {
		if (n.title.toLowerCase() !== name && baseName(n.path).toLowerCase() !== name) continue;
		if (!best) {
			best = n;
			continue;
		}
		const [a1, a2, a3] = rank(n);
		const [b1, b2, b3] = rank(best);
		if ((a1 - b1 || a2 - b2 || (a3 < b3 ? -1 : a3 > b3 ? 1 : 0)) < 0) best = n;
	}
	return best;
}

/**
 * What to write between [[ ]] to link to a note from a note in notebook:
 * its title, or its path when the title would find another note.
 */
export function wikiTarget(to: NoteRef, notebook: string, all: NoteRef[]): string {
	const plain = !/[[\]|#/]/.test(to.title);
	if (plain && resolveName(to.title.toLowerCase(), notebook, all)?.id === to.id) return to.title;
	// A path; one at the top of Notes needs the "/" to be read as a path.
	return to.path.includes('/') ? withoutExt(to.path) : `/${withoutExt(to.path)}`;
}
