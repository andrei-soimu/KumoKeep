<script lang="ts">
	import { api, errorMessage, m, ShareLinkRow, type Share } from '#lib';

	let shares = $state<Share[] | null>(null);
	let error = $state('');

	async function load() {
		try {
			shares = (await api.shares.list()).shares;
		} catch (err) {
			error = errorMessage(err);
		}
	}

	$effect(() => {
		load();
	});

	async function revoke(sh: Share) {
		if (!confirm(m.share_revoke_confirm())) return;
		error = '';
		try {
			await api.shares.revoke(sh.id);
			shares = shares?.filter((x) => x.id !== sh.id) ?? null;
		} catch (err) {
			error = errorMessage(err);
		}
	}
</script>

<svelte:head>
	<title>{m.shares_title()} · KumoKeep</title>
</svelte:head>

<section class="page">
	<header>
		<h1>{m.shares_title()}</h1>
		<p>{m.shares_intro()}</p>
	</header>

	{#if error}<p class="error" role="alert">{error}</p>{/if}

	{#if shares === null}
		<p class="muted">{m.common_loading()}</p>
	{:else if shares.length === 0}
		<p class="empty">{m.shares_empty()}</p>
	{:else}
		<ul class="list">
			{#each shares as sh (sh.id)}
				<ShareLinkRow share={sh} showPath onrevoke={() => revoke(sh)} />
			{/each}
		</ul>
	{/if}
</section>

<style>
	.page {
		max-width: 820px;
		display: flex;
		flex-direction: column;
		gap: 20px;
	}
	header {
		display: flex;
		flex-direction: column;
		gap: 6px;
	}
	h1 {
		font-size: 24px;
		font-weight: 700;
		letter-spacing: -0.02em;
	}
	header p,
	.muted {
		color: var(--muted);
	}
	.empty {
		padding: 24px;
		border: 1px dashed var(--line-strong);
		border-radius: var(--radius-lg);
		text-align: center;
		color: var(--muted);
	}
	.list {
		list-style: none;
		margin: 0;
		padding: 0;
		border: 1px solid var(--line);
		border-radius: var(--radius-lg);
		background: var(--surface);
	}
</style>
