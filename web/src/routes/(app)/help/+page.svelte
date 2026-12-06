<script lang="ts">
	import { getLocale, m, renderHelp } from '#lib';
	import en from '#lib/help/en.md?raw';
	import it from '#lib/help/it.md?raw';

	// How to use the web app, the desktop and mobile apps and the password
	// vault. The text is Markdown per language (src/lib/help), with {origin}
	// standing for this server's address.
	const guides: Record<string, string> = { en, it };
	const guide = $derived(
		renderHelp((guides[getLocale()] ?? en).replaceAll('{origin}', typeof location === 'undefined' ? '' : location.origin))
	);
</script>

<svelte:head>
	<title>{m.help_title()} · KumoKeep</title>
</svelte:head>

<section class="page">
	<header>
		<h1>{m.help_title()}</h1>
	</header>
	<div class="layout">
		<nav class="toc" aria-label={m.help_contents()}>
			<p class="toc-title">{m.help_contents()}</p>
			<ul>
				{#each guide.sections as s (s.id)}
					<li><a href="#{s.id}">{s.title}</a></li>
				{/each}
			</ul>
		</nav>
		<!-- The guide is bundled with the app and rendered without raw HTML. -->
		<article class="guide">{@html guide.html}</article>
	</div>
</section>

<style>
	.page {
		max-width: 1040px;
		display: flex;
		flex-direction: column;
		gap: 20px;
	}
	h1 {
		font-size: 24px;
		font-weight: 700;
		letter-spacing: -0.02em;
	}
	.layout {
		display: grid;
		grid-template-columns: 200px minmax(0, 1fr);
		gap: 40px;
		align-items: start;
	}
	.toc {
		position: sticky;
		top: 24px;
	}
	.toc-title {
		margin-bottom: 8px;
		font-size: 12px;
		font-weight: 600;
		text-transform: uppercase;
		letter-spacing: 0.04em;
		color: var(--muted);
	}
	.toc ul {
		list-style: none;
		margin: 0;
		padding: 0;
		display: flex;
		flex-direction: column;
		gap: 2px;
	}
	.toc a {
		display: block;
		padding: 5px 10px;
		border-radius: var(--radius);
		color: var(--text-2);
		text-decoration: none;
		font-size: 14px;
	}
	.toc a:hover {
		color: var(--text);
		background: var(--raised-hover);
	}
	.guide {
		max-width: 720px;
		line-height: 1.6;
		color: var(--text-2);
	}
	.guide :global(h2) {
		margin: 36px 0 10px;
		font-size: 19px;
		font-weight: 700;
		color: var(--text);
		scroll-margin-top: 24px;
	}
	.guide :global(p) {
		margin: 0 0 12px;
	}
	.guide :global(ul),
	.guide :global(ol) {
		margin: 0 0 12px;
		padding-left: 22px;
	}
	.guide :global(li) {
		margin-bottom: 6px;
	}
	.guide :global(strong) {
		color: var(--text);
		font-weight: 600;
	}
	.guide :global(code) {
		padding: 1px 6px;
		border-radius: 6px;
		background: var(--raised);
		font-size: 0.9em;
		overflow-wrap: anywhere;
	}
	.guide :global(a) {
		color: var(--link, var(--accent));
	}
	@media (max-width: 820px) {
		.layout {
			grid-template-columns: 1fr;
			gap: 16px;
		}
		.toc {
			position: static;
		}
		.toc ul {
			flex-direction: row;
			flex-wrap: wrap;
		}
	}
</style>
