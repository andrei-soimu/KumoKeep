<script lang="ts">
	import type { Snippet } from 'svelte';
	import { page } from '$app/state';
	import type { User } from './api';
	import Icon, { type IconName } from './Icon.svelte';
	import LanguageSelect from './LanguageSelect.svelte';
	import Logo from './Logo.svelte';
	import { m } from './paraglide/messages.js';

	// Sidebar + content layout for signed-in pages.
	let { user, onlogout, children }: { user: User; onlogout: () => void; children: Snippet } =
		$props();

	// Apps without an href aren't built yet and show as "soon".
	const apps: { icon: IconName; label: () => string; href?: string }[] = [
		{ icon: 'folder', label: m.nav_files, href: '/files' },
		{ icon: 'link', label: m.nav_shares, href: '/shares' },
		{ icon: 'trash', label: m.nav_trash, href: '/trash' },
		{ icon: 'note', label: m.nav_notes, href: '/notes' },
		{ icon: 'photo', label: m.nav_photos, href: '/photos' },
		{ icon: 'lock', label: m.vault_title, href: '/passwords' }
	];
	const current = (href: string) => (page.url.pathname.startsWith(href) ? 'page' : undefined);

	// Administrators are asked to turn on two-step sign-in (not required).
	const reminderKey = 'kk-two-step-reminder-dismissed';
	let dismissed = $state(typeof sessionStorage !== 'undefined' && sessionStorage.getItem(reminderKey) === '1');
	const remind = $derived(
		user.role === 'admin' && !user.two_step && !dismissed && !page.url.pathname.startsWith('/security')
	);
	function dismiss() {
		dismissed = true;
		sessionStorage.setItem(reminderKey, '1');
	}
</script>

<div class="shell">
	<aside class="sidebar">
		<a class="brand" href="/"><Logo /><span>KumoKeep</span></a>

		<nav aria-label={m.nav_apps_label()}>
			{#each apps as app (app.icon)}
				{#if app.href}
					<a class="nav-item link" href={app.href} aria-current={current(app.href)}>
						<Icon name={app.icon} />
						{app.label()}
					</a>
				{:else}
					<span class="nav-item" aria-disabled="true">
						<Icon name={app.icon} />
						{app.label()}
						<span class="soon">{m.nav_coming_soon()}</span>
					</span>
				{/if}
			{/each}
		</nav>

		<nav aria-label={m.nav_settings_label()}>
			<a class="nav-item link" href="/devices" aria-current={current('/devices')}>
				<Icon name="laptop" />
				{m.nav_devices()}
			</a>
			<a class="nav-item link" href="/security" aria-current={current('/security')}>
				<Icon name="shield" />
				{m.nav_security()}
			</a>
			{#if user.role === 'admin'}
				<a class="nav-item link" href="/activity" aria-current={current('/activity')}>
					<Icon name="activity" />
					{m.nav_activity()}
				</a>
			{/if}
		</nav>

		<div class="bottom">
			<LanguageSelect {user} />
			<div class="user">
				<span class="avatar" aria-hidden="true">{user.username.charAt(0).toUpperCase()}</span>
				<span class="who">
					<span class="name">{user.username}</span>
					<span class="role">{user.role === 'admin' ? m.home_role_admin() : m.home_role_user()}</span>
				</span>
				<button type="button" class="icon-btn" aria-label={m.logout_button()} title={m.logout_button()} onclick={onlogout}>
					<Icon name="logout" />
				</button>
			</div>
		</div>
	</aside>

	<main class="content">
		{#if remind}
			<div class="reminder" role="status">
				<Icon name="shield" />
				<span>{m.security_admin_reminder()}</span>
				<a class="btn btn-primary" href="/security">{m.security_admin_reminder_link()}</a>
				<button type="button" class="icon-btn" aria-label={m.security_admin_reminder_dismiss()} title={m.security_admin_reminder_dismiss()} onclick={dismiss}>
					<Icon name="close" />
				</button>
			</div>
		{/if}
		{@render children()}
	</main>
</div>

<style>
	.shell {
		min-height: 100vh;
		display: flex;
		flex-wrap: wrap;
	}
	.sidebar {
		flex: 1 1 232px;
		padding: 16px 12px;
		display: flex;
		flex-direction: column;
		gap: 20px;
		background: var(--bg-sidebar);
		border-right: 1px solid #1c2128;
	}
	.content {
		flex: 999 1 560px;
		min-width: 0;
		padding: 32px;
	}
	.reminder {
		display: flex;
		align-items: center;
		gap: 12px;
		max-width: 720px;
		margin-bottom: 24px;
		padding: 12px 12px 12px 16px;
		border: 1px solid var(--accent);
		border-radius: var(--radius-lg);
		background: var(--surface);
		color: var(--text-2);
		flex-wrap: wrap;
	}
	.reminder > span {
		flex: 1;
		min-width: 200px;
	}
	.reminder > :global(svg) {
		color: var(--accent);
	}
	.brand {
		display: flex;
		align-items: center;
		gap: 10px;
		padding: 4px 8px;
		color: var(--text);
		text-decoration: none;
		font-size: 15px;
		font-weight: 700;
		letter-spacing: -0.01em;
	}
	.brand:hover {
		color: var(--text);
	}
	nav {
		display: flex;
		flex-direction: column;
		gap: 2px;
	}
	.nav-item {
		display: flex;
		align-items: center;
		gap: 12px;
		height: 40px;
		padding: 0 12px;
		border-radius: var(--radius);
		color: var(--muted);
		font-weight: 500;
	}
	.nav-item.link {
		color: var(--text-2);
		text-decoration: none;
	}
	.nav-item.link:hover {
		background: var(--raised-hover);
		color: var(--text);
	}
	.nav-item.link[aria-current='page'] {
		background: var(--selected);
		color: var(--text);
	}
		.soon {
		margin-left: auto;
		padding: 0 6px;
		border-radius: 5px;
		background: #1a1e24;
		color: var(--faint);
		font-size: 11px;
		font-weight: 500;
	}
	.bottom {
		margin-top: auto;
		display: flex;
		flex-direction: column;
		gap: 14px;
		padding: 0 4px 0 8px;
	}
	.user {
		display: flex;
		align-items: center;
		gap: 10px;
	}
	.avatar {
		width: 32px;
		height: 32px;
		border-radius: 50%;
		background: #2a3550;
		color: #c4d6ff;
		display: flex;
		align-items: center;
		justify-content: center;
		font-size: 13px;
		font-weight: 600;
		flex: none;
	}
	.who {
		flex: 1;
		min-width: 0;
		display: flex;
		flex-direction: column;
	}
	.name {
		font-size: 13px;
		font-weight: 600;
		overflow: hidden;
		text-overflow: ellipsis;
	}
	.role {
		font-size: 12px;
		color: var(--muted);
	}
	@media (max-width: 820px) {
		.shell {
			flex-direction: column;
		}
		.sidebar {
			flex: none;
			border-right: 0;
			border-bottom: 1px solid #1c2128;
		}
		.content {
			padding: 24px 16px;
		}
	}
</style>
