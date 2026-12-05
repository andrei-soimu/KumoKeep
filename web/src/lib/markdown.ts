// Markdown preview for notes. Raw HTML in notes is shown as text (html:
// false), so a note can't run scripts or inject markup on our origin; links
// are limited to safe schemes by markdown-it's validateLink.
import MarkdownIt from 'markdown-it';
import { api } from './api';

const md = new MarkdownIt({ html: false, linkify: true, breaks: false });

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
export function renderNote(markdown: string, noteId: string): string {
	return md.render(stripFrontMatter(markdown), { noteId });
}

/** The text after "---\n…\n---" front matter, if there is any. */
export function stripFrontMatter(text: string): string {
	const m = /^﻿?---[ \t]*\r?\n[\s\S]*?\r?\n(?:---|\.\.\.)[ \t]*(?:\r?\n|$)/.exec(text);
	return m ? text.slice(m[0].length) : text;
}
