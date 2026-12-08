import { paraglideVitePlugin } from '@inlang/paraglide-js';
import adapter from '@sveltejs/adapter-static';
import { sveltekit } from '@sveltejs/kit/vite';
import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import { dirname, join } from 'node:path';
import { defineConfig } from 'vite';

// SvelteKit's route announcer (for screen readers) hides itself with an
// inline style attribute, which `style-src 'self'` blocks. Allow exactly that
// attribute by its hash ('unsafe-hashes' covers attributes, not <style>
// elements), read from the installed SvelteKit so an upgrade can't leave a
// stale hash behind. A build fails if the announcer is ever found missing.
function announcerStyleHash(): string {
	const require = createRequire(import.meta.url);
	const kit = dirname(require.resolve('@sveltejs/kit/package.json'));
	const root = readFileSync(join(kit, 'src/runtime/components/root.svelte'), 'utf8');
	const style = root.match(/id="svelte-announcer"[^>]*?style="([^"]+)"/s)?.[1];
	if (!style) throw new Error("SvelteKit's route announcer style not found; update vite.config.ts");
	return 'sha256-' + createHash('sha256').update(style).digest('base64');
}

export default defineConfig({
	plugins: [
		// Compiles messages/{en,it}.json into typed functions in src/lib/paraglide.
		// Locale order: the user's last choice (localStorage, synced with the
		// server's users.locale after login), then the browser's languages, then English.
		// Keep this strategy in sync with the `i18n` script in package.json.
		paraglideVitePlugin({
			project: './project.inlang',
			outdir: './src/lib/paraglide',
			strategy: ['localStorage', 'preferredLanguage', 'baseLocale'],
			emitTsDeclarations: true,
			// Static SPA: no server middleware, so no Node AsyncLocalStorage.
			disableAsyncLocalStorage: true
		}),
		sveltekit({
			compilerOptions: {
				// Force runes mode for the project, except for libraries. Can be removed in svelte 6.
				runes: ({ filename }) =>
					filename.split(/[/\\]/).includes('node_modules') ? undefined : true
			},

			// Static single-page app, embedded in the Go binary (see server/internal/web).
			// The Go server serves 200.html for every app route.
			adapter: adapter({ fallback: '200.html' }),

			// Emitted as a <meta> CSP with hashes for SvelteKit's inline bootstrap
			// script. The Go server adds frame-ancestors/base-uri/object-src as a header.
			csp: {
				mode: 'hash',
				directives: {
					'default-src': ['self'],
					'script-src': ['self'],
					'style-src': ['self', 'unsafe-hashes', announcerStyleHash() as `sha256-${string}`],
					'img-src': ['self', 'data:', 'blob:'],
					// PDF previews: a blob the app made, typed application/pdf.
					'frame-src': ['self', 'blob:'],
					'connect-src': ['self'],
					'font-src': ['self'],
					'form-action': ['self']
				}
			}
		})
	],
	server: {
		// `npm run dev` proxies API calls to a local `kumokeep serve`.
		proxy: {
			'/api': 'http://127.0.0.1:8080'
		}
	}
});
