<script lang="ts">
	import type { Snippet } from 'svelte';
	import LanguageSelect from './LanguageSelect.svelte';
	import Logo from './Logo.svelte';

	// Centred card used by the sign-in and registration pages.
	let {
		title,
		subtitle = '',
		children,
		after
	}: { title: string; subtitle?: string; children: Snippet; after?: Snippet } = $props();
</script>

<main class="auth">
	<header>
		<Logo size="lg" />
		<div class="heading">
			<h1>{title}</h1>
			{#if subtitle}<p>{subtitle}</p>{/if}
		</div>
	</header>

	<div class="card">{@render children()}</div>

	{#if after}<div class="after">{@render after()}</div>{/if}

	<footer><LanguageSelect /></footer>
</main>

<style>
	.auth {
		min-height: 100vh;
		padding: 48px 24px;
		display: flex;
		flex-direction: column;
		align-items: center;
		justify-content: center;
		gap: 28px;
	}
	header {
		display: flex;
		flex-direction: column;
		align-items: center;
		gap: 14px;
		text-align: center;
	}
	.heading {
		display: flex;
		flex-direction: column;
		gap: 6px;
	}
	h1 {
		font-size: 24px;
		font-weight: 700;
		letter-spacing: -0.02em;
	}
	.heading p {
		color: var(--muted);
	}
	.card {
		width: 100%;
		max-width: 380px;
		padding: 28px;
		border-radius: 16px;
		background: var(--surface);
		border: 1px solid var(--line);
	}
	.after {
		font-size: 13px;
		color: var(--muted);
		text-align: center;
	}
</style>
