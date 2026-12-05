<script lang="ts">
	import {
		api,
		errorMessage,
		Icon,
		m,
		masterKey,
		masterPasswordHash,
		PasswordInput,
		UnsupportedKdfError,
		type VaultStatus,
		type VaultTwoFactorSetup
	} from '#lib';

	// Two-step login for the vault: the master password (proved by its
	// hash, derived here) unlocks set-up and removal; a code from the
	// authenticator app turns it on and brings back the recovery code.
	let { status, onchange }: { status: VaultStatus; onchange: (notice: string) => void } = $props();

	type Step = 'idle' | 'password' | 'scan' | 'recovery' | 'disable';
	let step = $state<Step>('idle');
	let password = $state('');
	let code = $state('');
	let setup = $state<VaultTwoFactorSetup | null>(null);
	let recovery = $state('');
	let error = $state('');
	let busy = $state(false);
	let copied = $state(false);

	function reset() {
		step = 'idle';
		password = code = recovery = error = '';
		setup = null;
	}

	async function proveMaster() {
		if (!status.kdf || !status.email) throw new Error('vault not loaded');
		return masterPasswordHash(await masterKey(password, status.email, status.kdf), password);
	}

	async function run(fn: () => Promise<void>) {
		busy = true;
		error = '';
		try {
			await fn();
		} catch (err) {
			error = err instanceof UnsupportedKdfError ? m.vault_master_unsupported() : errorMessage(err);
		} finally {
			busy = false;
		}
	}

	const start = (e: SubmitEvent) => {
		e.preventDefault();
		return run(async () => {
			setup = await api.vault.twoFactorSetup(await proveMaster());
			password = '';
			step = 'scan';
		});
	};

	const enable = (e: SubmitEvent) => {
		e.preventDefault();
		return run(async () => {
			recovery = (await api.vault.enableTwoFactor(code.replace(/\s/g, ''))).recovery_code;
			setup = null;
			code = '';
			step = 'recovery';
		});
	};

	const disable = (e: SubmitEvent) => {
		e.preventDefault();
		return run(async () => {
			await api.vault.disableTwoFactor(await proveMaster());
			reset();
			onchange(m.vault_2fa_disabled_notice());
		});
	};

	function done() {
		reset();
		onchange(m.vault_2fa_enabled_notice());
	}

	async function copyKey() {
		if (!setup) return;
		await navigator.clipboard.writeText(setup.secret);
		copied = true;
		setTimeout(() => (copied = false), 2000);
	}

	// One square per dark module, with the 4-module quiet zone scanners need.
	const qrPath = (qr: VaultTwoFactorSetup['qr']) => {
		let d = '';
		for (let i = 0; i < qr.modules.length; i++) {
			if (qr.modules[i] === '1') d += `M${(i % qr.size) + 4} ${Math.floor(i / qr.size) + 4}h1v1h-1z`;
		}
		return d;
	};

	const groups = (s: string) => s.match(/.{1,4}/g)?.join(' ') ?? s;
</script>

<h2 class="section">{m.vault_2fa_title()}</h2>
<div class="card">
	{#if step === 'recovery'}
		<h3><Icon name="shield" size={18} />{m.vault_2fa_recovery_title()}</h3>
		<p>{m.vault_2fa_recovery_text()}</p>
		<code class="recovery">{recovery}</code>
		<div><button type="button" class="btn btn-primary" onclick={done}>{m.vault_2fa_saved()}</button></div>
	{:else}
		<p class="muted">{m.vault_2fa_intro()}</p>
		<p class="state" class:on={status.two_factor}>
			<Icon name={status.two_factor ? 'check' : 'info'} size={16} />
			{status.two_factor ? m.vault_2fa_on() : m.vault_2fa_off()}
		</p>
		{#if error}<p class="error" role="alert">{error}</p>{/if}

		{#if step === 'idle'}
			<div>
				{#if status.two_factor}
					<button type="button" class="btn" onclick={() => (step = 'disable')}>{m.vault_2fa_disable()}</button>
				{:else}
					<button type="button" class="btn" onclick={() => (step = 'password')}>
						<Icon name="shield" size={16} />{m.vault_2fa_setup()}
					</button>
				{/if}
			</div>
		{:else if step === 'password' || step === 'disable'}
			<form class="form" onsubmit={step === 'password' ? start : disable}>
				<p>{step === 'password' ? m.vault_2fa_password_prompt() : m.vault_2fa_disable_prompt()}</p>
				<div class="field">
					<label class="field-label" for="tf-password">{m.vault_password_label()}</label>
					<PasswordInput id="tf-password" bind:value={password} autocomplete="off" required />
				</div>
				<div class="actions">
					<button type="submit" class="btn btn-primary" disabled={busy || !password}>
						{busy ? m.vault_working() : step === 'password' ? m.vault_continue() : m.vault_2fa_disable()}
					</button>
					<button type="button" class="btn btn-ghost" disabled={busy} onclick={reset}>{m.vault_cancel()}</button>
				</div>
			</form>
		{:else if step === 'scan' && setup}
			<form class="form" onsubmit={enable}>
				<p>{m.vault_2fa_scan()}</p>
				<svg
					class="qr"
					viewBox="0 0 {setup.qr.size + 8} {setup.qr.size + 8}"
					role="img"
					aria-label={m.vault_2fa_qr_alt()}
					shape-rendering="crispEdges"
				>
					<rect width="100%" height="100%" fill="#fff" />
					<path d={qrPath(setup.qr)} fill="#000" />
				</svg>
				<div class="field">
					<span class="field-label">{m.vault_2fa_key_label()}</span>
					<div class="key">
						<code>{groups(setup.secret)}</code>
						<button type="button" class="btn" onclick={copyKey}>
							<Icon name="copy" size={16} />{copied ? m.vault_copied() : m.vault_copy()}
						</button>
					</div>
				</div>
				<div class="field">
					<label class="field-label" for="tf-code">{m.vault_2fa_code()}</label>
					<input
						id="tf-code"
						class="input code"
						bind:value={code}
						inputmode="numeric"
						autocomplete="one-time-code"
						maxlength="7"
						required
					/>
				</div>
				<div class="actions">
					<button type="submit" class="btn btn-primary" disabled={busy || code.replace(/\s/g, '').length !== 6}>
						{busy ? m.vault_working() : m.vault_2fa_enable()}
					</button>
					<button type="button" class="btn btn-ghost" disabled={busy} onclick={reset}>{m.vault_cancel()}</button>
				</div>
			</form>
		{/if}
	{/if}
</div>

<style>
	.section {
		font-size: 17px;
		margin-top: 8px;
	}
	.card {
		display: flex;
		flex-direction: column;
		gap: 14px;
		padding: 20px;
		border: 1px solid var(--line);
		border-radius: var(--radius-lg);
		background: var(--surface);
	}
	h3 {
		font-size: 15px;
		display: flex;
		align-items: center;
		gap: 8px;
	}
	.muted {
		color: var(--muted);
	}
	.state {
		display: flex;
		align-items: center;
		gap: 6px;
		font-size: 13px;
		color: var(--muted);
	}
	.state.on {
		color: var(--success);
	}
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
	.recovery {
		font-size: 16px;
		letter-spacing: 0.04em;
		align-self: flex-start;
	}
	.code {
		font: 500 18px var(--mono);
		letter-spacing: 0.2em;
		max-width: 180px;
	}
</style>
