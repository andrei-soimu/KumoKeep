#!/usr/bin/env node
// Checks that every translation catalog has exactly the same keys as English,
// no empty messages, and the same {placeholders} as the English message.
//
// Usage: node scripts/check-i18n.mjs   (run from the repository root)
//
// Catalog groups that don't exist yet (desktop, mobile) are skipped.

import { existsSync, readFileSync } from 'node:fs';
import { join } from 'node:path';

// Keep in sync with server/internal/locale and web/project.inlang/settings.json.
const BASE = 'en';
const LOCALES = ['en', 'it'];

const GROUPS = [
	{ name: 'web', file: (l) => `web/messages/${l}.json` },
	{ name: 'desktop ui', file: (l) => `desktop/ui/messages/${l}.json` },
	// Flutter ARB files: keys starting with "@" are metadata, not messages.
	{ name: 'mobile', file: (l) => `mobile/lib/l10n/app_${l}.arb` }
];

const root = new URL('..', import.meta.url).pathname;
const errors = [];

function load(path) {
	const data = JSON.parse(readFileSync(join(root, path), 'utf8'));
	return Object.fromEntries(
		Object.entries(data).filter(([k]) => !k.startsWith('$') && !k.startsWith('@'))
	);
}

// Top-level ICU argument names: "{min}", "{count, plural, ...}".
function placeholders(message) {
	return [...message.matchAll(/\{\s*([A-Za-z_]\w*)\s*[,}]/g)].map((m) => m[1]).sort().join(',');
}

let checked = 0;
for (const group of GROUPS) {
	const present = LOCALES.filter((l) => existsSync(join(root, group.file(l))));
	if (present.length === 0) continue;
	for (const l of LOCALES.filter((l) => !present.includes(l))) {
		errors.push(`${group.name}: missing catalog ${group.file(l)}`);
	}
	if (!present.includes(BASE)) continue;

	const base = load(group.file(BASE));
	for (const locale of present) {
		const path = group.file(locale);
		const cat = load(path);
		for (const [key, value] of Object.entries(cat)) {
			if (typeof value !== 'string' || value.trim() === '') {
				errors.push(`${path}: "${key}" is empty`);
			}
		}
		if (locale === BASE) continue;
		for (const key of Object.keys(base)) {
			if (!(key in cat)) errors.push(`${path}: missing "${key}"`);
			else if (placeholders(cat[key]) !== placeholders(base[key])) {
				errors.push(
					`${path}: "${key}" has placeholders {${placeholders(cat[key])}}, English has {${placeholders(base[key])}}`
				);
			}
		}
		for (const key of Object.keys(cat)) {
			if (!(key in base)) errors.push(`${path}: extra key "${key}" not in ${BASE}`);
		}
	}
	checked++;
	console.log(`✔ ${group.name}: ${Object.keys(base).length} messages × ${present.length} languages`);
}

// The web app's guide (/help) is Markdown per language: every language has
// one, with as many sections and {origin} placeholders as English, and its
// links to sections ("](#id)") go to one of its own headings (ids as
// renderHelp in web/src/lib/markdown.ts makes them).
const slug = (t) =>
	t
		.normalize('NFD')
		.replace(/[\u0300-\u036f]/g, '')
		.toLowerCase()
		.replace(/[^a-z0-9]+/g, '-')
		.replace(/^-|-$/g, '');
const guide = (l) => `web/src/lib/help/${l}.md`;
const shape = (text) => ({
	sections: [...text.matchAll(/^## (.+)$/gm)].map((m) => slug(m[1])),
	origins: (text.match(/\{origin\}/g) ?? []).length,
	anchors: [...text.matchAll(/\]\(#([^)]+)\)/g)].map((m) => m[1])
});
if (existsSync(join(root, guide(BASE)))) {
	const base = shape(readFileSync(join(root, guide(BASE)), 'utf8'));
	for (const l of LOCALES) {
		if (!existsSync(join(root, guide(l)))) {
			errors.push(`help: missing ${guide(l)}`);
			continue;
		}
		const g = shape(readFileSync(join(root, guide(l)), 'utf8'));
		if (g.sections.length !== base.sections.length) {
			errors.push(`${guide(l)}: ${g.sections.length} sections, English has ${base.sections.length}`);
		}
		if (g.origins !== base.origins) errors.push(`${guide(l)}: {origin} ${g.origins} times, English ${base.origins}`);
		for (const a of g.anchors) if (!g.sections.includes(a)) errors.push(`${guide(l)}: link to missing section #${a}`);
	}
	console.log(`✔ help: ${base.sections.length} sections × ${LOCALES.length} languages`);
}

if (errors.length) {
	console.error(`\n${errors.length} problem(s):`);
	for (const e of errors) console.error(`  ✘ ${e}`);
	process.exit(1);
}
if (checked === 0) {
	console.error('no catalogs found');
	process.exit(1);
}
