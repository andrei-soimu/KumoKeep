<script lang="ts">
	import {
		api,
		createPasskey,
		errorMessage,
		formatDate,
		formatRelative,
		Icon,
		m,
		passkeysSupported,
		suggestPasskeyName,
		type Passkey,
		type TwoStepStatus
	} from '#lib';
	import PasswordPrompt from './PasswordPrompt.svelte';
	import type { Change } from './change';

	// Passkeys: a second step after the password, or a sign-in on their own.
	let { status, onchange }: { status: TwoStepStatus; onchange: (c: Change) => void } = $props();

	const supported = passkeysSupported();
	let adding = $state(false);
	let name = $state('');
	let removing = $state<Passkey | null>(null);
	let renaming = $state<string | null>(null);
	let newName = $state('');
	let error = $state('');

	function startAdd() {
		name = suggestPasskeyName();
		adding = true;
		removing = null;
	}

	async function add(password: string) {
		const ceremony = await api.twoStep.passkeyOptions(password);
		const credential = await createPasskey(ceremony.options);
		const res = await api.twoStep.addPasskey(ceremony.token, name, credential);
		adding = false;
		onchange({ notice: m.security_passkey_added({ name: res.passkey.name }), codes: res.recovery_codes });
	}

	async function rename(p: Passkey, e: SubmitEvent) {
		e.preventDefault();
		error = '';
		try {
			await api.twoStep.renamePasskey(p.id, newName);
			renaming = null;
			onchange({});
		} catch (err) {
			error = errorMessage(err);
		}
	}

	const lastOne = $derived(status.passkeys.length === 1 && !status.totp);
</script>

<div class="card">
	<div class="head">
		<span class="head-icon"><Icon name="key" /></span>
		<div class="title">
			<h2>{m.security_passkeys_title()}</h2>
			<p class="muted">{m.security_passkeys_intro()}</p>
		</div>
		{#if status.passkeys.length}<span class="badge on"><Icon name="check" size={14} />{m.security_on()}</span>{/if}
	</div>

	{#if status.passkeys.length}
		<ul class="list">
			{#each status.passkeys as p (p.id)}
				<li class="row">
					{#if renaming === p.id}
						<form class="rename" onsubmit={(e) => rename(p, e)}>
							<label class="sr-only" for="rename-{p.id}">{m.security_passkey_name()}</label>
							<!-- svelte-ignore a11y_autofocus -->
							<input id="rename-{p.id}" class="input" bind:value={newName} maxlength="64" required autofocus />
							<button type="submit" class="btn btn-primary">{m.security_save()}</button>
							<button type="button" class="btn btn-ghost" onclick={() => ((renaming = null), (error = ''))}>
								{m.security_cancel()}
							</button>
						</form>
					{:else}
						<div class="info">
							<span class="name">{p.name}</span>
							<span class="meta">
								{p.synced ? m.security_passkey_synced() : m.security_passkey_device()} ·
								{m.security_passkey_added_on({ date: formatDate(p.created_at) })}
								{#if p.last_used_at}· {m.security_passkey_used({ when: formatRelative(p.last_used_at) })}{/if}
							</span>
						</div>
						<button
							type="button"
							class="icon-btn"
							aria-label={m.security_passkey_rename({ name: p.name })}
							title={m.security_passkey_rename({ name: p.name })}
							onclick={() => ((renaming = p.id), (newName = p.name), (removing = null))}
						>
							<Icon name="edit" size={16} />
						</button>
						<button
							type="button"
							class="icon-btn"
							aria-label={m.security_passkey_remove({ name: p.name })}
							title={m.security_passkey_remove({ name: p.name })}
							onclick={() => ((removing = p), (adding = false), (renaming = null))}
						>
							<Icon name="trash" size={16} />
						</button>
					{/if}
				</li>
			{/each}
		</ul>
	{/if}
	{#if error}<p class="error" role="alert">{error}</p>{/if}

	{#if removing}
		{@const p = removing}
		<PasswordPrompt
			prompt={lastOne ? m.security_passkey_remove_last_prompt({ name: p.name }) : m.security_passkey_remove_prompt({ name: p.name })}
			confirm={m.security_remove()}
			danger
			oncancel={() => (removing = null)}
			onconfirm={async (pw) => {
				await api.twoStep.deletePasskey(p.id, pw);
				removing = null;
				onchange({ notice: m.security_passkey_removed({ name: p.name }) });
			}}
		/>
	{:else if adding}
		<PasswordPrompt
			prompt={m.security_passkey_add_prompt()}
			confirm={m.security_continue()}
			oncancel={() => (adding = false)}
			onconfirm={add}
		>
			<div class="field">
				<label class="field-label" for="passkey-name">{m.security_passkey_name()}</label>
				<input id="passkey-name" class="input" bind:value={name} maxlength="64" required />
				<span class="hint">{m.security_passkey_name_hint()}</span>
			</div>
		</PasswordPrompt>
	{:else}
		<div>
			{#if supported}
				<button type="button" class="btn" onclick={startAdd}><Icon name="plus" size={16} />{m.security_passkey_add()}</button>
			{:else}
				<p class="hint">{m.error_passkey_unsupported()}</p>
			{/if}
		</div>
	{/if}
</div>

<style>
	.list {
		list-style: none;
		margin: 0;
		padding: 0;
		border: 1px solid var(--line);
		border-radius: var(--radius);
	}
	.row {
		display: flex;
		align-items: center;
		gap: 8px;
		padding: 10px 12px;
	}
	.row + .row {
		border-top: 1px solid var(--line);
	}
	.info {
		flex: 1;
		min-width: 0;
		display: flex;
		flex-direction: column;
		gap: 2px;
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
	.rename {
		flex: 1;
		display: flex;
		gap: 8px;
		flex-wrap: wrap;
	}
	.rename .input {
		flex: 1;
		min-width: 160px;
	}
</style>
