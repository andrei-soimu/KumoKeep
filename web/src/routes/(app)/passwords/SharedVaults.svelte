<script lang="ts">
	import {
		api,
		decryptText,
		encryptText,
		errorMessage,
		Icon,
		m,
		newOrganization,
		openOrgKey,
		PasswordInput,
		UnsupportedKdfError,
		unlockVault,
		VaultKeyError,
		wrapOrgKey,
		type UnlockedVault,
		type VaultCollectionGrant,
		type VaultKey,
		type VaultOrg,
		type VaultOrgRole,
		type VaultStatus
	} from '#lib';

	// Shared vaults ("organizations" in the Bitwarden apps). Keys are made
	// and opened here, in memory: unlocking with the master password opens
	// the user's private key, which opens each organization's key, which
	// encrypts collection names and is wrapped for every member added.
	let { status }: { status: VaultStatus } = $props();

	let orgs = $state<VaultOrg[]>([]);
	let vault = $state<UnlockedVault | null>(null);
	let orgKeys = $state<Record<string, VaultKey>>({});
	let names = $state<Record<string, string>>({});
	let error = $state('');
	let notice = $state('');
	let busy = $state(false);

	let password = $state('');
	let newName = $state('');
	let newCollection = $state<Record<string, string>>({});
	let renaming = $state<{ org: string; coll?: string; value: string } | null>(null);
	let deleting = $state<string | null>(null);
	let adding = $state<{ org: string; email: string; role: VaultOrgRole; access: Record<string, Access> } | null>(null);
	let editing = $state<{ org: string; member: string; role: VaultOrgRole; access: Record<string, Access> } | null>(null);

	// A user-role member's access to one collection.
	type Access = '' | 'edit' | 'edit_hide' | 'view' | 'view_hide';
	const accessOptions: { value: Access; label: () => string }[] = [
		{ value: '', label: m.vault_org_access_none },
		{ value: 'edit', label: m.vault_org_access_edit },
		{ value: 'edit_hide', label: m.vault_org_access_edit_hide },
		{ value: 'view', label: m.vault_org_access_view },
		{ value: 'view_hide', label: m.vault_org_access_view_hide }
	];
	const toAccess = (g: VaultCollectionGrant): Access =>
		((g.read_only ? 'view' : 'edit') + (g.hide_passwords ? '_hide' : '')) as Access;
	const toGrants = (access: Record<string, Access>): VaultCollectionGrant[] =>
		Object.entries(access)
			.filter(([, a]) => a)
			.map(([id, a]) => ({ id, read_only: a.startsWith('view'), hide_passwords: a.endsWith('_hide') }));

	const roleName = (r: VaultOrgRole) =>
		r === 0 ? m.vault_org_role_owner() : r === 1 ? m.vault_org_role_admin() : m.vault_org_role_user();

	async function load() {
		try {
			orgs = (await api.vault.orgs()).orgs;
			await openNames();
		} catch (err) {
			error = errorMessage(err);
		}
	}

	$effect(() => {
		load();
	});

	// Opens each organization's key and its collection names.
	async function openNames() {
		if (!vault) return;
		for (const o of orgs) {
			if (o.status !== 2) continue;
			try {
				orgKeys[o.id] ??= await openOrgKey(vault, o.key);
				for (const c of o.collections) names[c.id] ??= await decryptText(orgKeys[o.id], c.name);
			} catch {
				// A key that doesn't open leaves names hidden; the rest still works.
			}
		}
	}

	async function run(fn: () => Promise<void>, done?: string) {
		busy = true;
		error = notice = '';
		try {
			await fn();
			if (done) notice = done;
			await load();
		} catch (err) {
			error =
				err instanceof UnsupportedKdfError
					? m.vault_master_unsupported()
					: err instanceof VaultKeyError
						? m.vault_org_key_error()
						: errorMessage(err);
		} finally {
			busy = false;
		}
	}

	const unlock = (e: SubmitEvent) => {
		e.preventDefault();
		return run(async () => {
			if (!status.kdf || !status.email) throw new Error('vault not loaded');
			vault = await unlockVault(status.email, status.kdf, password, api.vault.unlockKey);
			password = '';
		});
	};

	function lock() {
		vault = null;
		orgKeys = {};
		names = {};
	}

	const create = (e: SubmitEvent) => {
		e.preventDefault();
		return run(async () => {
			const me = await api.vault.unlockKey(vault!.hash);
			const o = await newOrganization(me.public_key, m.vault_org_default_collection());
			await api.vault.createOrg({ name: newName.trim(), key: o.key, public_key: o.public_key, private_key: o.private_key, collection_name: o.collection_name });
			newName = '';
		}, m.vault_org_created());
	};

	const addCollection = (o: VaultOrg) => (e: SubmitEvent) => {
		e.preventDefault();
		return run(async () => {
			await api.vault.createCollection(o.id, await encryptText(orgKeys[o.id], newCollection[o.id].trim()));
			newCollection[o.id] = '';
		});
	};

	const saveRename = (e: SubmitEvent) => {
		e.preventDefault();
		const r = renaming!;
		return run(async () => {
			if (r.coll) {
				await api.vault.renameCollection(r.org, r.coll, await encryptText(orgKeys[r.org], r.value.trim()));
				delete names[r.coll];
			} else {
				await api.vault.renameOrg(r.org, r.value.trim());
			}
			renaming = null;
		});
	};

	const startAdd = (o: VaultOrg) =>
		(adding = { org: o.id, email: '', role: 2, access: Object.fromEntries(o.collections.map((c) => [c.id, ''])) });

	const add = (e: SubmitEvent) => {
		e.preventDefault();
		const a = adding!;
		return run(async () => {
			const who = await api.vault.findMember(a.org, a.email.trim());
			await api.vault.addMember(a.org, {
				user_id: who.user_id,
				role: a.role,
				key: await wrapOrgKey(orgKeys[a.org], who.public_key),
				collections: a.role === 2 ? toGrants(a.access) : []
			});
			adding = null;
		}, m.vault_org_member_added({ email: a.email.trim() }));
	};

	function startEdit(o: VaultOrg, member: VaultOrg['members'][number]) {
		const access: Record<string, Access> = Object.fromEntries(o.collections.map((c) => [c.id, '']));
		for (const g of member.collections) access[g.id] = toAccess(g);
		editing = { org: o.id, member: member.id, role: member.role, access };
	}

	const saveEdit = (e: SubmitEvent) => {
		e.preventDefault();
		const ed = editing!;
		return run(async () => {
			await api.vault.updateMember(ed.org, ed.member, { role: ed.role, collections: ed.role === 2 ? toGrants(ed.access) : [] });
			editing = null;
		});
	};

	const collectionName = (id: string) => names[id] ?? m.vault_org_name_locked();
</script>

<h2 class="section">{m.vault_org_title()}</h2>
<div class="card">
	<p class="muted">{m.vault_org_intro()}</p>
	{#if error}<p class="error" role="alert">{error}</p>{/if}
	{#if notice}<p class="notice" role="status">{notice}</p>{/if}

	{#if !vault}
		<form class="inline" onsubmit={unlock}>
			<div class="field grow">
				<label class="field-label" for="org-password">{m.vault_org_unlock_label()}</label>
				<PasswordInput id="org-password" bind:value={password} autocomplete="off" required />
			</div>
			<button type="submit" class="btn" disabled={busy || !password}><Icon name="lock" size={16} />{m.vault_org_unlock()}</button>
		</form>
		<p class="hint">{m.vault_org_unlock_help()}</p>
	{:else}
		<p class="unlocked">
			<Icon name="check" size={16} />{m.vault_org_unlocked()}
			<button type="button" class="btn btn-ghost" onclick={lock}>{m.vault_org_lock()}</button>
		</p>
	{/if}

	{#each orgs as o (o.id)}
		{@const admin = o.status === 2 && o.role <= 1}
		<section class="org" aria-labelledby="org-{o.id}">
			<div class="org-head">
				<h3 id="org-{o.id}"><Icon name="users" size={18} />{o.name}</h3>
				<span class="badge">{o.status === 0 ? m.vault_org_invited() : roleName(o.role)}</span>
			</div>

			{#if o.status === 0}
				<p>{m.vault_org_invitation()}</p>
				<div class="actions">
					<button type="button" class="btn btn-primary" disabled={busy} onclick={() => run(() => api.vault.acceptOrg(o.id), m.vault_org_accepted({ name: o.name }))}>{m.vault_org_accept()}</button>
					<button type="button" class="btn btn-ghost" disabled={busy} onclick={() => run(() => api.vault.leaveOrg(o.id))}>{m.vault_org_decline()}</button>
				</div>
			{:else}
				<h4>{m.vault_org_collections()}</h4>
				<ul class="rows">
					{#each o.collections as c (c.id)}
						<li>
							{#if renaming?.coll === c.id}
								<form class="inline" onsubmit={saveRename}>
									<input class="input grow" bind:value={renaming.value} aria-label={m.vault_org_collection_name()} maxlength="200" required />
									<button type="submit" class="btn btn-primary" disabled={busy}>{m.vault_org_save()}</button>
									<button type="button" class="btn btn-ghost" onclick={() => (renaming = null)}>{m.vault_cancel()}</button>
								</form>
							{:else}
								<span class="grow" class:locked={!names[c.id]}>{collectionName(c.id)}</span>
								<span class="meta">{m.vault_org_items({ count: c.items })}</span>
								{#if admin && orgKeys[o.id]}
									<button type="button" class="btn btn-ghost" onclick={() => (renaming = { org: o.id, coll: c.id, value: names[c.id] ?? '' })}>{m.vault_org_rename()}</button>
									<button type="button" class="btn btn-ghost" disabled={busy} onclick={() => run(() => api.vault.deleteCollection(o.id, c.id))}>{m.vault_org_delete()}</button>
								{/if}
							{/if}
						</li>
					{:else}
						<li class="meta">{m.vault_org_no_collections()}</li>
					{/each}
				</ul>
				{#if admin && orgKeys[o.id]}
					<form class="inline" onsubmit={addCollection(o)}>
						<input class="input grow" bind:value={newCollection[o.id]} placeholder={m.vault_org_collection_placeholder()} aria-label={m.vault_org_collection_name()} maxlength="200" />
						<button type="submit" class="btn" disabled={busy || !newCollection[o.id]?.trim()}><Icon name="plus" size={16} />{m.vault_org_add_collection()}</button>
					</form>
				{/if}

				{#if admin}
					<h4>{m.vault_org_members()}</h4>
					<ul class="rows">
						{#each o.members as mb (mb.id)}
							<li class="member">
								{#if editing?.member === mb.id}
									<form class="stack" onsubmit={saveEdit}>
										<strong>{mb.name} · {mb.email}</strong>
										{@render roleAndAccess(o, editing)}
										<div class="actions">
											<button type="submit" class="btn btn-primary" disabled={busy}>{m.vault_org_save()}</button>
											<button type="button" class="btn btn-ghost" onclick={() => (editing = null)}>{m.vault_cancel()}</button>
										</div>
									</form>
								{:else}
									<div class="grow info">
										<span>{mb.name} <span class="meta">{mb.email}</span></span>
										<span class="meta">
											{[
												roleName(mb.role),
												mb.status === 0 ? m.vault_org_invited() : '',
												mb.role === 2 ? m.vault_org_member_collections({ count: mb.collections.length }) : ''
											]
												.filter(Boolean)
												.join(' · ')}
										</span>
									</div>
									{#if mb.email !== status.email && (o.role === 0 || mb.role !== 0)}
										<button type="button" class="btn btn-ghost" onclick={() => startEdit(o, mb)}>{m.vault_org_edit()}</button>
										<button type="button" class="btn btn-ghost" disabled={busy} onclick={() => run(() => api.vault.removeMember(o.id, mb.id))}>{m.vault_org_remove()}</button>
									{/if}
								{/if}
							</li>
						{/each}
					</ul>
					{#if adding?.org === o.id}
						<form class="stack" onsubmit={add}>
							<div class="field">
								<label class="field-label" for="add-email-{o.id}">{m.vault_org_add_email()}</label>
								<input id="add-email-{o.id}" class="input" type="email" bind:value={adding.email} autocomplete="off" required />
								<span class="hint">{m.vault_org_add_help()}</span>
							</div>
							{@render roleAndAccess(o, adding)}
							<div class="actions">
								<button type="submit" class="btn btn-primary" disabled={busy}>{m.vault_org_add()}</button>
								<button type="button" class="btn btn-ghost" onclick={() => (adding = null)}>{m.vault_cancel()}</button>
							</div>
						</form>
					{:else if orgKeys[o.id]}
						<div><button type="button" class="btn" onclick={() => startAdd(o)}><Icon name="plus" size={16} />{m.vault_org_add_person()}</button></div>
					{/if}
				{/if}

				<div class="actions org-actions">
					{#if o.role === 0 && renaming?.org === o.id && !renaming.coll}
						<form class="inline" onsubmit={saveRename}>
							<input class="input" bind:value={renaming.value} aria-label={m.vault_org_name()} maxlength="50" required />
							<button type="submit" class="btn btn-primary" disabled={busy}>{m.vault_org_save()}</button>
							<button type="button" class="btn btn-ghost" onclick={() => (renaming = null)}>{m.vault_cancel()}</button>
						</form>
					{:else if deleting === o.id}
						<p class="warn"><Icon name="alert" size={16} />{m.vault_org_delete_confirm({ name: o.name })}</p>
						<button type="button" class="btn danger" disabled={busy} onclick={() => run(async () => { await api.vault.deleteOrg(o.id, vault!.hash); deleting = null; })}>{m.vault_org_delete_for_good()}</button>
						<button type="button" class="btn btn-ghost" onclick={() => (deleting = null)}>{m.vault_cancel()}</button>
					{:else}
						{#if o.role === 0}
							<button type="button" class="btn btn-ghost" onclick={() => (renaming = { org: o.id, value: o.name })}>{m.vault_org_rename()}</button>
							{#if vault}
								<button type="button" class="btn btn-ghost" onclick={() => (deleting = o.id)}>{m.vault_org_delete_vault()}</button>
							{/if}
						{/if}
						<button type="button" class="btn btn-ghost" disabled={busy} onclick={() => run(() => api.vault.leaveOrg(o.id), m.vault_org_left({ name: o.name }))}>{m.vault_org_leave()}</button>
					{/if}
				</div>
			{/if}
		</section>
	{:else}
		<p class="meta">{m.vault_org_none()}</p>
	{/each}

	{#if vault}
		<form class="inline" onsubmit={create}>
			<div class="field grow">
				<label class="field-label" for="org-new">{m.vault_org_new_label()}</label>
				<input id="org-new" class="input" bind:value={newName} maxlength="50" placeholder={m.vault_org_new_placeholder()} />
			</div>
			<button type="submit" class="btn" disabled={busy || !newName.trim()}><Icon name="plus" size={16} />{m.vault_org_create()}</button>
		</form>
	{/if}
</div>

{#snippet roleAndAccess(o: VaultOrg, form: { role: VaultOrgRole; access: Record<string, Access> })}
	<div class="field">
		<label class="field-label" for="role-{o.id}">{m.vault_org_role()}</label>
		<select id="role-{o.id}" class="input" bind:value={form.role}>
			{#if o.role === 0}<option value={0}>{m.vault_org_role_owner()}</option>{/if}
			<option value={1}>{m.vault_org_role_admin()}</option>
			<option value={2}>{m.vault_org_role_user()}</option>
		</select>
		<span class="hint">{form.role === 2 ? m.vault_org_role_user_help() : m.vault_org_role_admin_help()}</span>
	</div>
	{#if form.role === 2}
		<fieldset class="access">
			<legend class="field-label">{m.vault_org_access()}</legend>
			{#each o.collections as c (c.id)}
				<div class="access-row">
					<span class="grow" class:locked={!names[c.id]} aria-hidden="true">{collectionName(c.id)}</span>
					<select class="input" bind:value={form.access[c.id]} aria-label={collectionName(c.id)}>
						{#each accessOptions as opt (opt.value)}<option value={opt.value}>{opt.label()}</option>{/each}
					</select>
				</div>
			{/each}
		</fieldset>
	{/if}
{/snippet}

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
	.muted,
	.meta,
	.hint {
		color: var(--muted);
	}
	.meta,
	.hint {
		font-size: 13px;
	}
	.notice {
		padding: 10px 12px;
		border-radius: var(--radius);
		background: var(--raised);
		font-size: 13px;
	}
	.inline {
		display: flex;
		gap: 8px;
		align-items: flex-end;
		flex-wrap: wrap;
	}
	.stack {
		display: flex;
		flex-direction: column;
		gap: 12px;
		width: 100%;
	}
	.grow {
		flex: 1;
		min-width: 0;
	}
	.unlocked {
		display: flex;
		align-items: center;
		gap: 6px;
		color: var(--success);
		font-size: 13px;
	}
	.org {
		display: flex;
		flex-direction: column;
		gap: 10px;
		padding: 16px;
		border: 1px solid var(--line);
		border-radius: var(--radius);
		background: var(--bg);
	}
	.org-head {
		display: flex;
		align-items: center;
		gap: 10px;
	}
	h3 {
		font-size: 15px;
		display: flex;
		align-items: center;
		gap: 8px;
		flex: 1;
	}
	h4 {
		font-size: 13px;
		color: var(--muted);
		text-transform: uppercase;
		letter-spacing: 0.04em;
		margin-top: 4px;
	}
	.badge {
		font-size: 12px;
		padding: 2px 8px;
		border-radius: 999px;
		background: var(--raised);
		color: var(--muted);
	}
	.rows {
		list-style: none;
		margin: 0;
		padding: 0;
		display: flex;
		flex-direction: column;
	}
	.rows li {
		display: flex;
		align-items: center;
		gap: 8px;
		padding: 6px 0;
		flex-wrap: wrap;
	}
	.rows li + li {
		border-top: 1px solid var(--line);
	}
	.info {
		display: flex;
		flex-direction: column;
		gap: 2px;
	}
	.locked {
		color: var(--muted);
		font-style: italic;
	}
	.actions {
		display: flex;
		gap: 8px;
		align-items: center;
		flex-wrap: wrap;
	}
	.org-actions {
		margin-top: 4px;
	}
	.access {
		border: 0;
		padding: 0;
		margin: 0;
		display: flex;
		flex-direction: column;
		gap: 6px;
	}
	.access-row {
		display: flex;
		align-items: center;
		gap: 8px;
	}
	.access-row select {
		max-width: 260px;
	}
	.danger {
		color: var(--danger, #f28b82);
		border-color: currentColor;
	}
	.warn {
		display: flex;
		gap: 8px;
		align-items: flex-start;
		padding: 10px 12px;
		border-radius: var(--radius);
		background: #2a2414;
		color: #f2cf8a;
		font-size: 13px;
		width: 100%;
	}
</style>
