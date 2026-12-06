<script lang="ts">
	import type { Snippet } from 'svelte';
	import { errorMessage, m, PasswordInput } from '#lib';

	// Changes to two-step sign-in ask for the account password again.
	let {
		prompt,
		confirm,
		danger = false,
		onconfirm,
		oncancel,
		children
	}: {
		prompt: string;
		confirm: string;
		danger?: boolean;
		onconfirm: (password: string) => Promise<void>;
		oncancel: () => void;
		children?: Snippet;
	} = $props();

	let password = $state('');
	let busy = $state(false);
	let error = $state('');
	const id = `pw-${Math.random().toString(36).slice(2, 8)}`;

	async function submit(e: SubmitEvent) {
		e.preventDefault();
		busy = true;
		error = '';
		try {
			await onconfirm(password);
			password = '';
		} catch (err) {
			error = errorMessage(err);
		} finally {
			busy = false;
		}
	}
</script>

<form class="prompt" onsubmit={submit}>
	<p>{prompt}</p>
	{@render children?.()}
	<div class="field">
		<label class="field-label" for={id}>{m.security_password_label()}</label>
		<!-- svelte-ignore a11y_autofocus -->
		<PasswordInput {id} bind:value={password} autocomplete="current-password" required autofocus />
	</div>
	{#if error}<p class="error" role="alert">{error}</p>{/if}
	<div class="actions">
		<button type="submit" class="btn" class:btn-primary={!danger} class:danger disabled={busy || !password}>
			{busy ? m.security_working() : confirm}
		</button>
		<button type="button" class="btn btn-ghost" disabled={busy} onclick={oncancel}>{m.security_cancel()}</button>
	</div>
</form>

<style>
	.prompt {
		display: flex;
		flex-direction: column;
		gap: 14px;
		max-width: 420px;
	}
	.actions {
		display: flex;
		gap: 8px;
		flex-wrap: wrap;
	}
	.danger {
		color: var(--danger, #ff8a8a);
	}
</style>
