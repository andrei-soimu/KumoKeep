<script lang="ts">
	import { api, Icon, m, type TwoStepStatus } from '#lib';
	import PasswordPrompt from './PasswordPrompt.svelte';
	import type { Change } from './change';

	// One-time codes for when the phone and passkeys aren't at hand.
	let { status, onchange }: { status: TwoStepStatus; onchange: (c: Change) => void } = $props();
	let asking = $state(false);
	const low = $derived(status.recovery_codes_left <= 3);
</script>

<div class="card">
	<div class="head">
		<span class="head-icon"><Icon name="shield" /></span>
		<div class="title">
			<h2>{m.security_codes_title()}</h2>
			<p class="muted">{m.security_codes_intro()}</p>
		</div>
	</div>
	<p class="left" class:low>
		<Icon name={low ? 'alert' : 'info'} size={16} />
		{m.security_codes_left({ count: status.recovery_codes_left })}
	</p>
	{#if asking}
		<PasswordPrompt
			prompt={m.security_codes_new_prompt()}
			confirm={m.security_codes_new()}
			oncancel={() => (asking = false)}
			onconfirm={async (pw) => {
				const res = await api.twoStep.recoveryCodes(pw);
				asking = false;
				onchange({ codes: res.recovery_codes });
			}}
		/>
	{:else}
		<div><button type="button" class="btn" onclick={() => (asking = true)}>{m.security_codes_new()}</button></div>
	{/if}
</div>

<style>
	.left {
		display: flex;
		align-items: center;
		gap: 6px;
		font-size: 13px;
		color: var(--muted);
	}
	.left.low {
		color: var(--warning, #f0b45b);
	}
</style>
