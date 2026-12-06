<script lang="ts">
	import Icon from '$web/lib/Icon.svelte';
	import { m } from '../paraglide/messages.js';
	import { app, errorInfo, type Status } from './api';
	import { errorText } from './format';

	// A short guide to this app; the full one is the web app's Help page.
	let { status }: { status: Status } = $props();
	let error = $state('');

	async function openGuide() {
		error = '';
		try {
			await app.openURL(`${status.server}/help`);
		} catch (e) {
			error = errorText(errorInfo(e));
		}
	}
</script>

<div class="stack">
	{#if error}<p class="error" role="alert">{error}</p>{/if}

	<section class="card stack">
		<h2>{m.help_title()}</h2>
		<ul class="guide">
			<li>{m.help_sync()}</li>
			<li>{m.help_background()}</li>
			<li>{m.help_conflicts()}</li>
			<li>{m.help_deletes()}</li>
			<li>{m.help_passwords({ address: `${status.server}/vault` })}</li>
			<li>{m.help_terminal()}</li>
		</ul>
	</section>

	<section class="card stack">
		<h2>{m.help_more_title()}</h2>
		<p class="hint">{m.help_more_body()}</p>
		<div class="row">
			<button class="btn" onclick={openGuide}>
				<Icon name="external" size={16} />{m.help_open_guide()}
			</button>
		</div>
	</section>
</div>

<style>
	.guide {
		margin: 0;
		padding-left: 20px;
		display: flex;
		flex-direction: column;
		gap: 8px;
		line-height: 1.5;
	}
</style>
