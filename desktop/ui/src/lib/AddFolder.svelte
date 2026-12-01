<script lang="ts">
	import { onMount } from 'svelte';
	import { m } from '../paraglide/messages.js';
	import { app, errorInfo } from './api';
	import { basename, errorText, tildify } from './format';

	let { onclose }: { onclose: () => void } = $props();

	let local = $state('');
	let remote = $state('');
	let folders = $state<string[]>([]);
	let busy = $state(false);
	let error = $state('');

	onMount(() => {
		app.remoteFolders()
			.then((f) => (folders = f ?? []))
			.catch(() => {}); // only suggestions
	});

	async function choose() {
		error = '';
		try {
			const p = await app.chooseFolder();
			if (!p) return;
			local = p;
			if (!remote) remote = '/' + basename(p);
		} catch (e) {
			error = errorText(errorInfo(e));
		}
	}

	async function submit(e: SubmitEvent) {
		e.preventDefault();
		busy = true;
		error = '';
		try {
			await app.addPair(local, remote.trim());
			onclose();
		} catch (err) {
			error = errorText(errorInfo(err));
		} finally {
			busy = false;
		}
	}
</script>

<form class="card stack" onsubmit={submit}>
	<h2>{m.add_title()}</h2>
	{#if error}<p class="error" role="alert">{error}</p>{/if}
	<div class="field">
		<span class="field-label">{m.add_local()}</span>
		<div class="row">
			<span class="chosen selectable" class:muted={!local}>{local ? tildify(local) : m.add_none()}</span>
			<button type="button" class="btn" onclick={choose}>{m.add_choose()}</button>
		</div>
	</div>
	<label class="field">
		<span class="field-label">{m.add_remote()}</span>
		<input class="input" bind:value={remote} list="remote-folders" placeholder="/Documents" spellcheck="false" />
		<datalist id="remote-folders">
			{#each folders as f (f)}<option value={f}></option>{/each}
		</datalist>
		<span class="hint">{m.add_remote_hint()}</span>
	</label>
	<div class="row">
		<button class="btn btn-primary" type="submit" disabled={busy || !local || !remote.trim()}>
			{busy ? m.common_working() : m.add_submit()}
		</button>
		<button type="button" class="btn btn-ghost" onclick={onclose}>{m.common_cancel()}</button>
	</div>
</form>

<style>
	h2 {
		font-size: 17px;
	}
	.chosen {
		flex: 1;
		min-width: 0;
		height: 44px;
		display: flex;
		align-items: center;
		padding: 0 14px;
		border-radius: 9px;
		border: 1px solid var(--line-strong);
		background: #0f1216;
		overflow: hidden;
		white-space: nowrap;
		text-overflow: ellipsis;
	}
</style>
