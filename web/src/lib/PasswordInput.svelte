<script lang="ts">
	import type { HTMLInputAttributes } from 'svelte/elements';
	import Icon from './Icon.svelte';
	import { m } from './paraglide/messages.js';

	let { value = $bindable(''), ...rest }: HTMLInputAttributes & { value?: string } = $props();
	let shown = $state(false);
</script>

<div class="wrap">
	<input class="input" type={shown ? 'text' : 'password'} bind:value {...rest} />
	<button
		type="button"
		class="icon-btn toggle"
		aria-label={shown ? m.password_hide() : m.password_show()}
		aria-pressed={shown}
		onclick={() => (shown = !shown)}
	>
		<Icon name={shown ? 'eyeOff' : 'eye'} />
	</button>
</div>

<style>
	.wrap {
		position: relative;
	}
	.wrap .input {
		padding-right: 48px;
	}
	.toggle {
		position: absolute;
		right: 4px;
		top: 4px;
	}
</style>
