<script lang="ts">
	import { goto } from '$app/navigation';
	import {
		api,
		ApiError,
		AppShell,
		DeviceIcon,
		errorMessage,
		followUserLocale,
		formatDate,
		formatRelative,
		m,
		type Device,
		type User
	} from '#lib';

	let user = $state<User | null>(null);
	let devices = $state<Device[] | null>(null);
	let error = $state('');

	async function load() {
		try {
			const u = await api.me();
			user = u;
			followUserLocale(u);
			devices = (await api.devices()).devices;
		} catch (err) {
			if (err instanceof ApiError && err.status === 401) {
				goto('/?next=/devices');
				return;
			}
			error = errorMessage(err);
		}
	}

	$effect(() => {
		load();
	});

	async function revoke(d: Device) {
		if (!confirm(m.devices_revoke_confirm({ name: d.name }))) return;
		error = '';
		try {
			await api.revokeDevice(d.id);
			devices = devices?.filter((x) => x.id !== d.id) ?? null;
		} catch (err) {
			error = errorMessage(err);
		}
	}

	async function logout() {
		await api.logout();
		goto('/');
	}

	const scopeLabel = (s: string) =>
		s === 'vault.backup' ? m.device_scope_vault_backup() : m.device_scope_files();
</script>

<svelte:head>
	<title>{m.devices_title()} · KumoKeep</title>
</svelte:head>

{#if user}
	<AppShell {user} onlogout={logout}>
		<section class="page">
			<header>
				<h1>{m.devices_title()}</h1>
				<p>{m.devices_intro()}</p>
			</header>

			{#if error}<p class="error" role="alert">{error}</p>{/if}

			{#if devices === null}
				<p class="muted">{m.common_loading()}</p>
			{:else if devices.length === 0}
				<p class="empty">{m.devices_empty()}</p>
			{:else}
				<ul class="list">
					{#each devices as d (d.id)}
						<li class="row">
							<span class="icon"><DeviceIcon kind={d.kind} /></span>
							<div class="info">
								<span class="name">{d.name}</span>
								<span class="meta">
									{m.devices_last_active({ when: formatRelative(d.last_seen_at) })} ·
									{m.devices_added({ date: formatDate(d.created_at) })}
								</span>
								<span class="scopes">
									{#each d.scopes as s (s)}<span class="tag">{scopeLabel(s)}</span>{/each}
								</span>
							</div>
							<button type="button" class="btn btn-ghost" onclick={() => revoke(d)}>
								{m.devices_revoke()}
							</button>
						</li>
					{/each}
				</ul>
			{/if}
		</section>
	</AppShell>
{:else if error}
	<p class="error" role="alert">{error}</p>
{/if}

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
	.muted,
	.empty {
		color: var(--muted);
	}
	.empty {
		padding: 24px;
		border: 1px dashed var(--line-strong);
		border-radius: var(--radius-lg);
		text-align: center;
	}
	.list {
		list-style: none;
		margin: 0;
		padding: 0;
		border: 1px solid var(--line);
		border-radius: var(--radius-lg);
		background: var(--surface);
	}
	.row {
		display: flex;
		align-items: center;
		gap: 14px;
		padding: 14px 16px;
	}
	.row + .row {
		border-top: 1px solid var(--line);
	}
	.icon {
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
	.info {
		flex: 1;
		min-width: 0;
		display: flex;
		flex-direction: column;
		gap: 3px;
	}
	.name {
		font-weight: 600;
		overflow: hidden;
		text-overflow: ellipsis;
	}
	.meta {
		font-size: 13px;
		color: var(--muted);
	}
	.scopes {
		display: flex;
		flex-wrap: wrap;
		gap: 6px;
		margin-top: 4px;
	}
	.tag {
		padding: 1px 8px;
		border-radius: 999px;
		background: var(--raised);
		border: 1px solid var(--line);
		color: var(--text-2);
		font-size: 12px;
	}
</style>
