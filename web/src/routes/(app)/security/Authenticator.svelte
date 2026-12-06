<script lang="ts">
	import { api, errorMessage, Icon, m, type TotpSetup, type TwoStepStatus } from '#lib';
	import PasswordPrompt from './PasswordPrompt.svelte';
	import type { Change } from './change';

	// The authenticator app: the password starts set-up, a code from the app
	// turns it on; removing it asks for the password too.
	let { status, onchange }: { status: TwoStepStatus; onchange: (c: Change) => void } = $props();

	type Step = 'idle' | 'password' | 'scan' | 'remove';
	let step = $state<Step>('idle');
	let setup = $state<TotpSetup | null>(null);
	let code = $state('');
	let error = $state('');
	let busy = $state(false);
	let copied = $state(false);

	function reset() {
		step = 'idle';
		setup = null;
		code = error = '';
	}

	async function enable(e: SubmitEvent) {
		e.preventDefault();
		busy = true;
		error = '';
		try {
			const res = await api.twoStep.enableTotp(code.replace(/\s/g, ''));
			reset();
			onchange({ notice: m.security_totp_added(), codes: res.recovery_codes });
		} catch (err) {
			error = errorMessage(err);
		} finally {
			busy = false;
		}
	}

	async function copyKey() {
		if (!setup) return;
		await navigator.clipboard.writeText(setup.secret);
		copied = true;
		setTimeout(() => (copied = false), 2000);
	}

	// One square per dark module, with the 4-module quiet zone scanners need.
	const qrPath = (qr: TotpSetup['qr']) => {
		let d = '';
		for (let i = 0; i < qr.modules.length; i++) {
			if (qr.modules[i] === '1') d += `M${(i % qr.size) + 4} ${Math.floor(i / qr.size) + 4}h1v1h-1z`;
		}
		return d;
	};
	const groups = (s: string) => s.match(/.{1,4}/g)?.join(' ') ?? s;
</script>

<div class="card">
	<div class="head">
		<span class="head-icon"><Icon name="phone" /></span>
		<div class="title">
			<h2>{m.security_totp_title()}</h2>
			<p class="muted">{m.security_totp_intro()}</p>
		</div>
		{#if status.totp}<span class="badge on"><Icon name="check" size={14} />{m.security_on()}</span>{/if}
	</div>

	{#if step === 'idle'}
		<div>
			{#if status.totp}
				<button type="button" class="btn" onclick={() => (step = 'remove')}>{m.security_totp_remove()}</button>
			{:else}
				<button type="button" class="btn" onclick={() => (step = 'password')}>
					<Icon name="plus" size={16} />{m.security_totp_setup()}
				</button>
			{/if}
		</div>
	{:else if step === 'password'}
		<PasswordPrompt
			prompt={m.security_totp_password_prompt()}
			confirm={m.security_continue()}
			oncancel={reset}
			onconfirm={async (pw) => {
				setup = await api.twoStep.totpSetup(pw);
				step = 'scan';
			}}
		/>
	{:else if step === 'remove'}
		<PasswordPrompt
			prompt={status.passkeys.length ? m.security_totp_remove_prompt() : m.security_totp_remove_last_prompt()}
			confirm={m.security_totp_remove()}
			danger
			oncancel={reset}
			onconfirm={async (pw) => {
				await api.twoStep.disableTotp(pw);
				reset();
				onchange({ notice: m.security_totp_removed() });
			}}
		/>
	{:else if step === 'scan' && setup}
		<form class="form" onsubmit={enable}>
			<p>{m.security_totp_scan()}</p>
			<svg
				class="qr"
				viewBox="0 0 {setup.qr.size + 8} {setup.qr.size + 8}"
				role="img"
				aria-label={m.security_totp_qr_alt()}
				shape-rendering="crispEdges"
			>
				<rect width="100%" height="100%" fill="#fff" />
				<path d={qrPath(setup.qr)} fill="#000" />
			</svg>
			<div class="field">
				<span class="field-label">{m.security_totp_key_label()}</span>
				<div class="key">
					<code>{groups(setup.secret)}</code>
					<button type="button" class="btn" onclick={copyKey}>
						<Icon name={copied ? 'check' : 'copy'} size={16} />{copied ? m.security_copied() : m.security_copy()}
					</button>
				</div>
			</div>
			<div class="field">
				<label class="field-label" for="totp-code">{m.security_totp_code()}</label>
				<input
					id="totp-code"
					class="input code"
					bind:value={code}
					inputmode="numeric"
					autocomplete="one-time-code"
					maxlength="7"
					required
				/>
			</div>
			{#if error}<p class="error" role="alert">{error}</p>{/if}
			<div class="actions">
				<button type="submit" class="btn btn-primary" disabled={busy || code.replace(/\s/g, '').length !== 6}>
					{busy ? m.security_working() : m.security_totp_enable()}
				</button>
				<button type="button" class="btn btn-ghost" disabled={busy} onclick={reset}>{m.security_cancel()}</button>
			</div>
		</form>
	{/if}
</div>

<style>
	.form {
		display: flex;
		flex-direction: column;
		gap: 14px;
		max-width: 420px;
	}
	.actions,
	.key {
		display: flex;
		gap: 8px;
		align-items: center;
		flex-wrap: wrap;
	}
	.qr {
		width: 200px;
		height: 200px;
		border-radius: var(--radius);
	}
	code {
		font: 500 13px var(--mono);
		padding: 8px 10px;
		border-radius: var(--radius);
		background: #1a1e24;
		border: 1px solid var(--line-strong);
		user-select: all;
		overflow-wrap: anywhere;
	}
	.code {
		font: 500 18px var(--mono);
		letter-spacing: 0.2em;
		max-width: 180px;
	}
</style>
