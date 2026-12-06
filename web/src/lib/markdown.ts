// Markdown preview for notes. Raw HTML in notes is shown as text (html:
// false), so a note can't run scripts or inject markup on our origin; links
// are limited to safe schemes by markdown-it's validateLink.
import MarkdownIt from 'markdown-it';
import { api } from './api';
import { hrefPath, wikiKey } from './notelinks';

const md = new MarkdownIt({ html: false, linkify: true, breaks: false });

/** What the preview needs to show links between notes. */
export type NoteEnv = {
	noteId: string;
	/** The note's path under Notes, for relative links. */
	path: string;
	/** Resolved link keys → the note they point to. */
	links: Record<string, string>;
	/** The tooltip of links to notes that don't exist yet. */
	missingTitle?: string;
};

// [[Target]], [[Target|label]], [[Target#Heading]]: links to other notes.
// ![[embeds]] are left as text.
md.inline.ruler.before('link', 'wikilink', (state, silent) => {
	const src = state.src;
	const start = state.pos;
	if (src.charCodeAt(start) !== 0x5b || src.charCodeAt(start + 1) !== 0x5b) return false;
	if (start > 0 && src.charCodeAt(start - 1) === 0x21) return false; // "!"
	const end = src.indexOf(']]', start + 2);
	if (end < 0) return false;
	const inner = src.slice(start + 2, end);
	if (!inner.trim() || /[[\]\n]/.test(inner)) return false;
	const bar = inner.indexOf('|');
	const target = bar < 0 ? inner : inner.slice(0, bar);
	const key = wikiKey(target);
	if (!key) return false;
	if (!silent) {
		const label = (bar < 0 ? target.split('#')[0] : inner.slice(bar + 1)).trim() || target.trim();
		const open = state.push('notelink_open', 'a', 1);
		open.meta = { key, target: target.split('#')[0].trim() };
		const t = state.push('text', '', 0);
		t.content = label;
		state.push('notelink_close', 'a', -1);
	}
	state.pos = end + 2;
	return true;
});

/** The attributes of a link to a note: opens it, or makes it if it's missing. */
function noteLinkAttrs(key: string, target: string, env: NoteEnv | undefined): string {
	const id = env?.links?.[key];
	const esc = md.utils.escapeHtml;
	if (id) return ` href="?note=${esc(encodeURIComponent(id))}" class="note-link" data-note-id="${esc(id)}"`;
	const title = env?.missingTitle ? ` title="${esc(env.missingTitle)}"` : '';
	return ` href="#" class="note-link missing" data-note-key="${esc(key)}" data-note-target="${esc(target)}"${title}`;
}

md.renderer.rules.notelink_open = (tokens, idx, _options, env) =>
	`<a${noteLinkAttrs(tokens[idx].meta.key, tokens[idx].meta.target, env)}>`;
md.renderer.rules.notelink_close = () => '</a>';

const external = /^[a-z][a-z0-9+.-]*:/i;

// Images: relative paths load through the note's attachment endpoint; others
// (remote URLs) are blocked by the CSP anyway, so they are left as links.
md.renderer.rules.image = (tokens, idx, options, env, self) => {
	const token = tokens[idx];
	// What markdown-it's own image rule does: alt is the text inside [].
	token.attrSet('alt', self.renderInlineAsText(token.children ?? [], options, env));
	const src = token.attrGet('src') ?? '';
	const noteId: string | undefined = env?.noteId;
	if (noteId && src && !external.test(src) && !src.startsWith('//')) {
		token.attrSet('src', api.notes.attachmentUrl(noteId, safeDecode(src.split(/[?#]/)[0])));
		token.attrSet('loading', 'lazy');
	}
	return self.renderToken(tokens, idx, options);
};

// Links to other sites open in a new tab.
const defaultLinkOpen =
	md.renderer.rules.link_open ?? ((tokens, idx, options, _env, self) => self.renderToken(tokens, idx, options));
md.renderer.rules.link_open = (tokens, idx, options, env, self) => {
	const href = tokens[idx].attrGet('href') ?? '';
	// [the plan](Plan.md): another note. markdown-it has encoded the href.
	const to = env?.path !== undefined ? hrefPath(href, env.path) : '';
	if (to) return `<a${noteLinkAttrs(`path:${to.slice(1).toLowerCase()}`, to, env)}>`;
	if (external.test(href)) {
		tokens[idx].attrSet('target', '_blank');
		tokens[idx].attrSet('rel', 'noopener noreferrer');
	}
	return defaultLinkOpen(tokens, idx, options, env, self);
};

function safeDecode(s: string): string {
	try {
		return decodeURIComponent(s);
	} catch {
		return s;
	}
}

/** Renders a note's Markdown to HTML, front matter left out. */
export function renderNote(markdown: string, env: NoteEnv): string {
	return md.render(stripFrontMatter(markdown), env);
}

/** The text after "---\n…\n---" front matter, if there is any. */
export function stripFrontMatter(text: string): string {
	const m = /^﻿?---[ \t]*\r?\n[\s\S]*?\r?\n(?:---|\.\.\.)[ \t]*(?:\r?\n|$)/.exec(text);
	return m ? text.slice(m[0].length) : text;
}

// The in-app guide (src/lib/help/<locale>.md): headings get ids, so the
// table of contents and links between sections work.
const helpMd = new MarkdownIt({ html: false, linkify: false });

/** "Desktop app (Linux)" → "desktop-app-linux". */
export function slug(text: string): string {
	return text
		.normalize('NFD')
		.replace(/[\u0300-\u036f]/g, '')
		.toLowerCase()
		.replace(/[^a-z0-9]+/g, '-')
		.replace(/^-|-$/g, '');
}

/** Renders the guide; sections are its "##" headings. */
export function renderHelp(markdown: string): { html: string; sections: { id: string; title: string }[] } {
	const tokens = helpMd.parse(markdown, {});
	const sections: { id: string; title: string }[] = [];
	tokens.forEach((t, i) => {
		if (t.type === 'heading_open' && t.tag === 'h2') {
			const title = tokens[i + 1]?.content ?? '';
			const id = slug(title);
			t.attrSet('id', id);
			sections.push({ id, title });
		}
	});
	return { html: helpMd.renderer.render(tokens, helpMd.options, {}), sections };
}
