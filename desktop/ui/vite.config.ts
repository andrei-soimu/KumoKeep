import { paraglideVitePlugin } from '@inlang/paraglide-js';
import { svelte } from '@sveltejs/vite-plugin-svelte';
import { fileURLToPath } from 'node:url';
import { defineConfig } from 'vite';

// The window of kumokeep-desktop: a plain Svelte app, built into dist/ and
// embedded in the binary (see embed.go). It reuses the web app's stylesheet
// and components through the $web alias.
export default defineConfig({
	plugins: [
		// Keep the strategy in sync with the `i18n` script in package.json.
		// The language comes from the system, set at startup (src/main.ts).
		paraglideVitePlugin({
			project: './project.inlang',
			outdir: './src/paraglide',
			strategy: ['globalVariable', 'baseLocale'],
			emitTsDeclarations: true,
			disableAsyncLocalStorage: true
		}),
		svelte()
	],
	resolve: {
		alias: { $web: fileURLToPath(new URL('../../web/src', import.meta.url)) },
		// Components under ../../web must use this app's Svelte, not web/'s copy.
		dedupe: ['svelte']
	},
	build: { outDir: 'dist', emptyOutDir: true, assetsInlineLimit: 0 }
});
