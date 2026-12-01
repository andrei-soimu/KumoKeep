<script lang="ts">
	import { onMount } from 'svelte';
	import Icon from '$web/lib/Icon.svelte';
	import { m } from '../paraglide/messages.js';
	import { app, errorInfo, type Info, type Status } from './api';
	import { errorText } from './format';

	let { status, info }: { status: Status; info: Info } = $props();

	let autostart = $state(false);
	let confirmSignOut = $state(false);
	let busy = $state(false);
	let error = $state('');

	onMount(() => {
		app.autostart().then((on) => (autostart = on)).catch(() => {});
	});

	async function act(f: () => Promise<unknown>) {
		busy = true;
		error = '';
		try {
			await f();
		} catch (e) {
			error = errorText(errorInfo(e));
		} finally {
			busy = false;
		}
	}

	async function toggleAutostart(e: Event) {
		const on = (e.currentTarget as HTMLInputElement).checked;
		await act(async () => {
			await app.setAutostart(on);
			autostart = on;
		});
		autostart = await app.autostart().catch(() => autostart);
	}
</script>

<div class="stack">
	{#if error}<p class="error" role="alert">{error}</p>{/if}

	<section class="card stack">
		<h2>{m.settings_account()}</h2>
		<p class="selectable">
			{m.settings_signed_in({ server: status.server ?? '', device: status.device_name ?? '' })}
		</p>
		<div class="row">
			<button class="btn" onclick={() => act(app.openWeb)}>
				<Icon name="external" size={16} />{m.settings_open_web()}
			</button>
			<button class="btn btn-ghost" onclick={() => (confirmSignOut = !confirmSignOut)}>
				<Icon name="logout" size={16} />{m.settings_sign_out()}
			</button>
		</div>
		{#if confirmSignOut}
			<div class="notice block">
				<span>{m.settings_sign_out_confirm()}</span>
				<div class="row">
					<button class="btn" disabled={busy} onclick={() => act(app.logout)}>{m.settings_sign_out()}</button>
					<button class="btn btn-ghost" onclick={() => (confirmSignOut = false)}>{m.common_cancel()}</button>
				</div>
			</div>
		{/if}
	</section>

	<section class="card stack">
		<h2>{m.settings_app()}</h2>
		<label class="check">
			<input type="checkbox" checked={autostart} disabled={busy} onchange={toggleAutostart} />
			<span>
				{m.settings_startup()}
				<span class="hint">{m.settings_startup_hint()}</span>
			</span>
		</label>
		<p class="hint">{m.settings_language()}</p>
		<p class="hint selectable">{m.settings_version({ version: info.version })}</p>
	</section>
</div>

<style>
	h2 {
		font-size: 15px;
	}
	.block {
		flex-direction: column;
	}
	.check {
		display: flex;
		gap: 10px;
		align-items: flex-start;
		cursor: pointer;
	}
	.check input {
		margin-top: 3px;
		accent-color: var(--accent);
	}
	.check > span {
		display: flex;
		flex-direction: column;
		gap: 2px;
	}
</style>
