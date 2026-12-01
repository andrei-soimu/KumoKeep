<script lang="ts">
	import Logo from '$web/lib/Logo.svelte';
	import { m } from '../paraglide/messages.js';
	import { app, errorInfo } from './api';
	import { errorText } from './format';

	let busy = $state(false);
	let error = $state('');

	async function start() {
		busy = true;
		error = '';
		try {
			await app.startService();
		} catch (e) {
			error = errorText(errorInfo(e));
		} finally {
			busy = false;
		}
	}
</script>

<div class="centered">
	<div class="card stack">
		<Logo size="lg" />
		<h1>{m.service_title()}</h1>
		<p class="muted">{m.service_body()}</p>
		{#if error}<p class="error selectable" role="alert">{error}</p>{/if}
		<button class="btn btn-primary btn-lg" disabled={busy} onclick={start}>
			{busy ? m.common_working() : m.service_start()}
		</button>
		<p class="hint">
			{m.service_manual()}<br />
			<code class="selectable">systemctl --user enable --now kumokeep-sync</code>
		</p>
	</div>
</div>

<style>
	h1 {
		font-size: 20px;
	}
	.hint {
		line-height: 2;
	}
</style>
