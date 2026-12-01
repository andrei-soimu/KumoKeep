<script lang="ts">
	import Logo from '$web/lib/Logo.svelte';
	import { Clipboard } from '@wailsio/runtime';
	import { m } from '../paraglide/messages.js';
	import { app, errorInfo, type Info, type Status } from './api';
	import { errorText } from './format';

	let { status, info }: { status: Status; info: Info } = $props();

	const lastServerKey = 'kumokeep.lastServer';
	let server = $state(localStorage.getItem(lastServerKey) ?? '');
	// svelte-ignore state_referenced_locally
	let device = $state(info.hostname); // only the starting value
	let busy = $state(false);
	let error = $state('');
	let copied = $state(false);

	const login = $derived(status.login);
	const waiting = $derived(!!login?.url && !login.error);
	// A failed sign-in from the daemon (denied, timed out) shows until retried.
	const shownError = $derived(error || (login?.error ? errorText(login.error) : ''));

	async function submit(e: SubmitEvent) {
		e.preventDefault();
		busy = true;
		error = '';
		try {
			await app.login(server.trim(), device.trim());
			localStorage.setItem(lastServerKey, server.trim());
		} catch (err) {
			error = errorText(errorInfo(err));
		} finally {
			busy = false;
		}
	}

	async function copy() {
		if (!login?.url) return;
		await Clipboard.SetText(login.url);
		copied = true;
		setTimeout(() => (copied = false), 2000);
	}
</script>

<div class="centered">
	<div class="card stack">
		<Logo size="lg" />
		{#if waiting && login}
			<h1>{m.signin_waiting_title()}</h1>
			<p class="muted">{m.signin_waiting_body({ server: login.server })}</p>
			<button class="btn btn-primary btn-lg" onclick={() => login.url && app.openURL(login.url)}>
				{m.signin_open_again()}
			</button>
			<div class="row">
				<button class="btn" onclick={copy}>{copied ? m.signin_copied() : m.signin_copy()}</button>
				<button class="btn btn-ghost" onclick={() => app.cancelLogin()}>{m.common_cancel()}</button>
			</div>
		{:else}
			<h1>{m.signin_title()}</h1>
			{#if status.error?.code === 'signed_out'}
				<p class="notice warn">{m.signin_revoked()}</p>
			{:else}
				<p class="muted">{m.signin_body()}</p>
			{/if}
			{#if shownError}<p class="error" role="alert">{shownError}</p>{/if}
			<form class="stack" onsubmit={submit}>
				<label class="field">
					<span class="field-label">{m.signin_server()}</span>
					<input
						class="input"
						bind:value={server}
						placeholder="cloud.example.com"
						autocomplete="url"
						spellcheck="false"
						required
					/>
					<span class="hint">{m.signin_server_hint()}</span>
				</label>
				<label class="field">
					<span class="field-label">{m.signin_device()}</span>
					<input class="input" bind:value={device} spellcheck="false" />
					<span class="hint">{m.signin_device_hint()}</span>
				</label>
				<button class="btn btn-primary btn-lg" type="submit" disabled={busy || !server.trim()}>
					{busy ? m.common_working() : m.signin_submit()}
				</button>
			</form>
		{/if}
	</div>
</div>

<style>
	h1 {
		font-size: 20px;
	}
</style>
