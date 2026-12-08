<script lang="ts">
	import '$web/app.css';
	import './app.css';
	import { onMount } from 'svelte';
	import Icon from '$web/lib/Icon.svelte';
	import Logo from '$web/lib/Logo.svelte';
	import { m } from './paraglide/messages.js';
	import { app, onState, errorInfo, type AppState, type Info, type Status } from './lib/api';
	import { errorText } from './lib/format';
	import ServiceStopped from './lib/ServiceStopped.svelte';
	import SignIn from './lib/SignIn.svelte';
	import Folders from './lib/Folders.svelte';
	import Activity from './lib/Activity.svelte';
	import Help from './lib/Help.svelte';
	import Settings from './lib/Settings.svelte';
	import VaultBackups from './lib/VaultBackups.svelte';

	let { info }: { info: Info } = $props();

	let appState = $state<AppState>({ daemon: 'connecting', status: null });
	let tab = $state<'folders' | 'activity' | 'vault' | 'settings' | 'help'>('folders');
	let now = $state(Date.now());
	let actionError = $state('');
	let busy = $state(false);

	onMount(() => {
		const stop = onState((s) => (appState = s));
		app.state().then((s) => (appState = s));
		const tick = setInterval(() => (now = Date.now()), 30_000);
		return () => {
			stop();
			clearInterval(tick);
		};
	});

	const status = $derived(appState.status);
	const signedIn = $derived(!!status && status.state !== 'signed_out');

	// Something in a pair needs the user.
	function needsLook(st: Status): boolean {
		return st.pairs.some((p) => p.error || p.held_local || p.held_remote || p.conflicts.length);
	}

	const pill = $derived.by(() => {
		if (!status) return { cls: '', icon: 'check' as const, text: '' };
		switch (status.state) {
			case 'syncing':
				return { cls: 'syncing', icon: 'refresh' as const, text: m.state_syncing() };
			case 'paused':
				return { cls: 'paused', icon: 'pause' as const, text: m.state_paused() };
			case 'offline':
				if (status.error?.code === 'keyring_locked')
					return { cls: 'warn', icon: 'lock' as const, text: m.state_keyring_locked() };
				return { cls: 'warn', icon: 'alert' as const, text: m.state_offline() };
		}
		if (needsLook(status)) return { cls: 'warn', icon: 'alert' as const, text: m.state_attention() };
		return { cls: 'ok', icon: 'check' as const, text: m.state_idle() };
	});

	async function act(f: () => Promise<unknown>) {
		busy = true;
		actionError = '';
		try {
			await f();
		} catch (e) {
			actionError = errorText(errorInfo(e));
		} finally {
			busy = false;
		}
	}
</script>

{#if appState.daemon === 'connecting'}
	<div class="centered muted">{m.connecting()}</div>
{:else if appState.daemon === 'stopped' || !status}
	<ServiceStopped />
{:else if !signedIn}
	<SignIn {status} {info} />
{:else}
	<div class="shell">
		<header class="top">
			<Logo />
			<div class="who">
				<strong>KumoKeep</strong>
				<span class="muted selectable">
					{m.header_account({ device: status.device_name ?? '', server: status.server ?? '' })}
				</span>
			</div>
			<span class="pill {pill.cls}"><Icon name={pill.icon} size={14} />{pill.text}</span>
			<div class="row">
				<button
					class="btn"
					disabled={busy || status.state === 'paused' || status.state === 'syncing'}
					onclick={() => act(app.syncNow)}
				>
					<Icon name="refresh" size={16} />{m.action_sync_now()}
				</button>
				{#if status.state === 'paused'}
					<button class="btn btn-primary" disabled={busy} onclick={() => act(app.resume)}>
						<Icon name="play" size={16} />{m.action_resume()}
					</button>
				{:else}
					<button class="btn" disabled={busy} onclick={() => act(app.pause)}>
						<Icon name="pause" size={16} />{m.action_pause()}
					</button>
				{/if}
			</div>
		</header>

		{#if status.state === 'offline' || status.state === 'paused' || status.tokens_in_file || actionError}
			<div class="banners">
				{#if actionError}
					<p class="error" role="alert">{actionError}</p>
				{/if}
				{#if status.state === 'offline' && status.error?.code === 'keyring_locked'}
					<p class="notice warn"><Icon name="lock" size={16} />{m.error_keyring_locked()}</p>
				{:else if status.state === 'offline'}
					<p class="notice warn">
						<Icon name="alert" size={16} />
						<span>
							{m.error_offline()}
							{m.offline_detail()}
							{#if status.error?.message}<span class="muted selectable">({status.error.message})</span>{/if}
						</span>
					</p>
				{:else if status.state === 'paused'}
					<p class="notice"><Icon name="pause" size={16} />{m.paused_detail()}</p>
				{/if}
				{#if status.tokens_in_file}
					<p class="notice"><Icon name="lock" size={16} />{m.tokens_file()}</p>
				{/if}
			</div>
		{/if}

		<nav class="tabs" aria-label="KumoKeep">
			<button class:active={tab === 'folders'} onclick={() => (tab = 'folders')}>
				<Icon name="folder" size={16} />{m.tab_folders()}
			</button>
			<button class:active={tab === 'activity'} onclick={() => (tab = 'activity')}>
				<Icon name="activity" size={16} />{m.tab_activity()}
			</button>
			<button class:active={tab === 'vault'} onclick={() => (tab = 'vault')}>
				<Icon name="lock" size={16} />{m.tab_vault()}
			</button>
			<button class:active={tab === 'settings'} onclick={() => (tab = 'settings')}>
				<Icon name="settings" size={16} />{m.tab_settings()}
			</button>
			<button class:active={tab === 'help'} onclick={() => (tab = 'help')}>
				<Icon name="info" size={16} />{m.tab_help()}
			</button>
		</nav>

		<main>
			{#if tab === 'folders'}
				<Folders {status} {now} />
			{:else if tab === 'activity'}
				<Activity {status} {now} />
			{:else if tab === 'vault'}
				<VaultBackups {status} {now} />
			{:else if tab === 'help'}
				<Help {status} />
			{:else}
				<Settings {status} {info} />
			{/if}
		</main>
	</div>
{/if}

<style>
	.shell {
		height: 100%;
		display: flex;
		flex-direction: column;
	}
	.top {
		display: flex;
		align-items: center;
		gap: 12px;
		padding: 14px 20px;
		background: var(--bg-sidebar);
		border-bottom: 1px solid var(--line);
	}
	.who {
		display: flex;
		flex-direction: column;
		min-width: 0;
		flex: 1;
		line-height: 1.3;
	}
	.who span {
		font-size: 12px;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.pill {
		display: inline-flex;
		align-items: center;
		gap: 6px;
		height: 26px;
		padding: 0 10px;
		border-radius: 13px;
		font-size: 12px;
		font-weight: 500;
		background: var(--raised);
		color: var(--text-2);
		white-space: nowrap;
	}
	.pill.ok {
		color: var(--success);
	}
	.pill.syncing {
		color: var(--accent);
	}
	.pill.warn {
		color: #f2cf8a;
		background: #2a2414;
	}
	.banners {
		display: flex;
		flex-direction: column;
		gap: 8px;
		padding: 12px 20px 0;
	}
	.tabs {
		display: flex;
		gap: 4px;
		padding: 12px 20px 0;
		border-bottom: 1px solid var(--line);
	}
	.tabs button {
		display: inline-flex;
		align-items: center;
		gap: 8px;
		padding: 8px 12px 10px;
		border: 0;
		border-bottom: 2px solid transparent;
		background: none;
		color: var(--muted);
		font: 500 13px var(--font);
		cursor: pointer;
	}
	.tabs button:hover {
		color: var(--text);
	}
	.tabs button.active {
		color: var(--text);
		border-bottom-color: var(--accent);
	}
	main {
		flex: 1;
		overflow: auto;
		padding: 20px;
	}
</style>
