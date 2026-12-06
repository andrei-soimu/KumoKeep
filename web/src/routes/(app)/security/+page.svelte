<script lang="ts">
	import { getContext } from 'svelte';
	import { ActivityList, api, errorMessage, Icon, m, type TwoStepStatus, type User } from '#lib';
	import Authenticator from './Authenticator.svelte';
	import NewRecoveryCodes from './NewRecoveryCodes.svelte';
	import Passkeys from './Passkeys.svelte';
	import RecoveryCodes from './RecoveryCodes.svelte';
	import type { Change } from './change';

	// Two-step sign-in for the KumoKeep account (the vault has its own, on
	// the Passwords page).
	const session = getContext<{ readonly user: User | null } | undefined>('session');

	let status = $state<TwoStepStatus | null>(null);
	let codes = $state<string[] | null>(null);
	let notice = $state('');
	let error = $state('');

	async function load() {
		try {
			status = await api.twoStep.status();
			// The sidebar's reminder follows.
			if (session?.user) session.user.two_step = status.enabled;
		} catch (err) {
			error = errorMessage(err);
		}
	}

	$effect(() => {
		load();
	});

	function changed(c: Change) {
		notice = c.notice ?? '';
		if (c.codes?.length) codes = c.codes;
		load();
	}
</script>

<svelte:head>
	<title>{m.security_title()} · KumoKeep</title>
</svelte:head>

<section class="page">
	<header>
		<h1>{m.security_title()}</h1>
		<p>{m.security_intro()}</p>
	</header>

	{#if error}<p class="error" role="alert">{error}</p>{/if}

	{#if status === null}
		{#if !error}<p class="muted">{m.common_loading()}</p>{/if}
	{:else}
		<p class="state" class:on={status.enabled} role="status">
			<Icon name={status.enabled ? 'check' : 'info'} size={16} />
			{status.enabled ? m.security_state_on() : m.security_state_off()}
		</p>
		{#if notice}<p class="notice" role="status">{notice}</p>{/if}

		{#if codes}
			<NewRecoveryCodes {codes} ondone={() => (codes = null)} />
		{/if}

		<Passkeys {status} onchange={changed} />
		<Authenticator {status} onchange={changed} />
		{#if status.enabled}
			<RecoveryCodes {status} onchange={changed} />
		{/if}
		<p class="hint">{m.security_footer()}</p>
	{/if}

	<div class="card">
		<div class="head">
			<span class="head-icon"><Icon name="activity" /></span>
			<div class="title">
				<h2>{m.activity_mine_title()}</h2>
				<p class="muted">{m.activity_mine_intro()}</p>
			</div>
		</div>
		<ActivityList load={api.myActivity} />
	</div>
</section>

<style>
	.page {
		max-width: 720px;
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
	.state {
		display: flex;
		align-items: center;
		gap: 8px;
		font-weight: 500;
		color: var(--text-2);
	}
	.state.on {
		color: var(--success);
	}
	.notice {
		padding: 10px 14px;
		border-radius: var(--radius);
		background: var(--raised);
		border: 1px solid var(--line);
	}

	/* Shared by the cards. */
	.page :global(.card) {
		display: flex;
		flex-direction: column;
		gap: 14px;
		padding: 20px;
		border: 1px solid var(--line);
		border-radius: var(--radius-lg);
		background: var(--surface);
	}
	.page :global(.head) {
		display: flex;
		align-items: flex-start;
		gap: 14px;
	}
	.page :global(.head-icon) {
		width: 40px;
		height: 40px;
		flex: none;
		border-radius: var(--radius);
		background: var(--raised);
		display: flex;
		align-items: center;
		justify-content: center;
		color: var(--accent);
	}
	.page :global(.head .title) {
		flex: 1;
		display: flex;
		flex-direction: column;
		gap: 4px;
	}
	.page :global(.head h2) {
		font-size: 16px;
	}
	.page :global(.muted) {
		color: var(--muted);
	}
	.page :global(.badge) {
		display: inline-flex;
		align-items: center;
		gap: 4px;
		padding: 2px 8px;
		border-radius: 999px;
		font-size: 12px;
		font-weight: 500;
		background: var(--raised);
		border: 1px solid var(--line);
	}
	.page :global(.badge.on) {
		color: var(--success);
	}
</style>
