<script lang="ts">
	import '../app.css';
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
