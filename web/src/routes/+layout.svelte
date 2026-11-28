<script lang="ts">
	import favicon from '#lib/assets/favicon.svg';
	import { getLocale } from '#lib';
	import type { LayoutProps } from './$types';

	let { children }: LayoutProps = $props();

	// Screen readers, hyphenation and spell-checking follow the page language.
	$effect(() => {
		document.documentElement.lang = getLocale();
	});
</script>

<svelte:head>
	<link rel="icon" href={favicon} />
</svelte:head>

{@render children()}

<style>
	:global(body) {
		font-family: system-ui, sans-serif;
	}
	/* SvelteKit's screen-reader route announcer hides itself with an inline
	   style, which our CSP (no inline styles) blocks. Hide it from here instead. */
	:global(#svelte-announcer) {
		position: absolute;
		left: 0;
		top: 0;
		width: 1px;
		height: 1px;
		overflow: hidden;
		white-space: nowrap;
		clip-path: inset(50%);
	}
	:global(main) {
		max-width: 24rem;
		margin: 4rem auto;
		padding: 0 1rem;
	}
	:global(form) {
		display: grid;
		gap: 0.75rem;
	}
	:global(form label) {
		display: grid;
		gap: 0.25rem;
	}
	:global(.hint) {
		font-size: 0.85rem;
		color: #555;
	}
	:global(.error) {
		color: #b00020;
	}
	:global(footer) {
		margin-top: 2rem;
	}
</style>
