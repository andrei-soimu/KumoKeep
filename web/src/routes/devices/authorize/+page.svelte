<script lang="ts">
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import {
		api,
		ApiError,
		AuthShell,
		DeviceIcon,
		errorMessage,
		followUserLocale,
		Icon,
		m,
		type User
	} from '#lib';

	// A native app (desktop, mobile, CLI) opens this page to sign in, per
	// RFC 8252: /devices/authorize?device_name=…&device_kind=desktop
	//   &scope=files%20vault.backup&redirect_uri=http://127.0.0.1:PORT/…
	//   &code_challenge=…&code_challenge_method=S256&state=…
	// The server validates everything again on Allow / Deny.
	const q = page.url.searchParams;
	const kind = q.get('device_kind') ?? 'desktop';
	const requested = (q.get('scope') ?? 'files').split(/\s+/).filter(Boolean);
	const redirectUri = q.get('redirect_uri') ?? '';
	const challenge = q.get('code_challenge') ?? '';
	const method = q.get('code_challenge_method') ?? '';
	const oauthState = q.get('state') ?? '';

	function looksValid(): boolean {
		try {
			const u = new URL(redirectUri);
			return (
				u.protocol === 'http:' &&
				(u.hostname === '127.0.0.1' || u.hostname === '[::1]') &&
				u.port !== '' &&
				challenge !== '' &&
				method === 'S256'
			);
		} catch {
			return false;
		}
	}
	const valid = looksValid();

	let user = $state<User | null>(null);
	let deviceName = $state(q.get('device_name') ?? '');
	let allowVaultBackup = $state(false); // opt-in, never pre-ticked
	let error = $state('');
	let busy = $state(false);
	let returning = $state(false);

	$effect(() => {
		api
			.me()
			.then((u) => {
				user = u;
				followUserLocale(u);
			})
			.catch((err) => {
				if (err instanceof ApiError && err.status === 401) {
					goto(`/?next=${encodeURIComponent(page.url.pathname + page.url.search)}`);
				} else {
					error = errorMessage(err);
				}
			});
	});

	async function decide(approve: boolean) {
		error = '';
		busy = true;
		const scopes = ['files'];
		if (allowVaultBackup && requested.includes('vault.backup')) scopes.push('vault.backup');
		try {
			const { redirect_url } = await api.authorizeDevice({
				device_name: deviceName,
				device_kind: kind,
				scopes,
				redirect_uri: redirectUri,
				code_challenge: challenge,
				code_challenge_method: method,
				state: oauthState,
				approve
			});
			returning = true;
			// Hand the result to the app listening on the loopback address.
			window.location.href = redirect_url;
		} catch (err) {
			error = errorMessage(err);
			busy = false;
		}
	}

	const kindLabel = () =>
		kind === 'mobile'
			? m.device_kind_mobile()
			: kind === 'cli'
				? m.device_kind_cli()
				: m.device_kind_desktop();
</script>

<svelte:head>
	<title>{m.device_authorize_title()} · KumoKeep</title>
</svelte:head>

<AuthShell title={m.device_authorize_title()} subtitle={m.device_authorize_subtitle()}>
	{#if !valid}
		<p class="error" role="alert">{m.device_authorize_invalid()}</p>
	{:else if !user}
		{#if error}<p class="error" role="alert">{error}</p>{:else}<p class="muted">{m.common_loading()}</p>{/if}
	{:else if returning}
		<p class="muted" aria-live="polite">{m.device_authorize_returning()}</p>
	{:else}
		<div class="consent">
			<div class="device">
				<span class="device-icon"><DeviceIcon {kind} size={22} /></span>
				<div class="field grow">
					<label class="field-label" for="device-name">{m.device_name_label()} · {kindLabel()}</label>
					<input id="device-name" class="input" bind:value={deviceName} maxlength="64" required />
				</div>
			</div>

			<div class="scopes">
				<p class="field-label">{m.device_authorize_will_be_able()}</p>
				<ul>
					<li><Icon name="folder" /> {m.device_scope_files()}</li>
				</ul>
				{#if requested.includes('vault.backup')}
					<label class="check">
						<input type="checkbox" bind:checked={allowVaultBackup} />
						<span>
							<span>{m.device_scope_vault_backup()}</span>
							<span class="hint">{m.device_scope_vault_backup_hint()}</span>
						</span>
					</label>
				{/if}
			</div>

			<p class="warning"><Icon name="shield" /> <span>{m.device_authorize_warning()}</span></p>

			{#if error}<p class="error" role="alert">{error}</p>{/if}

			<div class="actions">
				<button type="button" class="btn btn-ghost" disabled={busy} onclick={() => decide(false)}>
					{m.device_authorize_deny()}
				</button>
				<button
					type="button"
					class="btn btn-primary"
					disabled={busy || !deviceName.trim()}
					onclick={() => decide(true)}
				>
					{m.device_authorize_approve()}
				</button>
			</div>
		</div>
	{/if}

	{#snippet after()}
		{#if user}{m.device_authorize_signed_in_as({ username: user.username })}{/if}
	{/snippet}
</AuthShell>

<style>
	.consent {
		display: flex;
		flex-direction: column;
		gap: 20px;
	}
	.device {
		display: flex;
		gap: 12px;
		align-items: flex-end;
	}
	.device-icon {
		width: 44px;
		height: 44px;
		flex: none;
		border-radius: var(--radius);
		background: var(--raised);
		border: 1px solid var(--line);
		display: flex;
		align-items: center;
		justify-content: center;
		color: var(--accent);
	}
	.grow {
		flex: 1;
		min-width: 0;
	}
	.scopes {
		display: flex;
		flex-direction: column;
		gap: 10px;
	}
	ul {
		list-style: none;
		margin: 0;
		padding: 0;
	}
	li {
		display: flex;
		gap: 10px;
		align-items: center;
		color: var(--text-2);
	}
	.check {
		display: flex;
		gap: 10px;
		align-items: flex-start;
		cursor: pointer;
		color: var(--text-2);
	}
	.check input {
		margin-top: 3px;
		accent-color: var(--accent);
	}
	.check > span {
		display: flex;
		flex-direction: column;
		gap: 2px;
	}
	.warning {
		display: flex;
		gap: 10px;
		align-items: flex-start;
		padding: 12px;
		border-radius: var(--radius);
		background: var(--surface-2);
		border: 1px solid var(--line);
		color: var(--muted);
		font-size: 13px;
		line-height: 1.5;
	}
	.actions {
		display: flex;
		gap: 10px;
		justify-content: flex-end;
	}
	.muted {
		color: var(--muted);
	}
</style>
