<script lang="ts">
	import { api, type Locale, type User } from './api';
	import Icon from './Icon.svelte';
	import { errorMessage, getLocale, languageName, locales } from './i18n';
	import { m } from './paraglide/messages.js';
	import { setLocale } from './paraglide/runtime.js';

	// With a signed-in user the choice is saved to their account; otherwise
	// only in this browser.
	let { user = null }: { user?: User | null } = $props();
	let error = $state('');

	async function change(e: Event) {
		const locale = (e.currentTarget as HTMLSelectElement).value as Locale;
		error = '';
		try {
			if (user) await api.updateMe({ locale });
			setLocale(locale); // reloads the page in the new language
		} catch (err) {
			error = errorMessage(err);
		}
	}
</script>

<label class="language">
	<Icon name="globe" size={16} />
	<span class="sr-only">{m.settings_language_label()}</span>
	<select value={getLocale()} onchange={change}>
		{#each locales as locale (locale)}
			<option value={locale} lang={locale}>{languageName(locale)}</option>
		{/each}
	</select>
</label>
{#if error}<p class="error" role="alert">{error}</p>{/if}

<style>
	.language {
		display: inline-flex;
		gap: 8px;
		align-items: center;
		color: var(--muted);
		font-size: 13px;
	}
	select {
		height: 36px;
		padding: 0 10px;
		border-radius: var(--radius);
		border: 1px solid #222831;
		background: var(--surface);
		color: var(--text-2);
		font: 400 13px var(--font);
		cursor: pointer;
	}
	select:hover {
		border-color: var(--line-hover);
	}
</style>
