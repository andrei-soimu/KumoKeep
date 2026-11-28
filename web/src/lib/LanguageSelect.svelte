<script lang="ts">
	import { api, type Locale, type User } from './api';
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
	{m.settings_language_label()}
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
		gap: 0.5rem;
		align-items: center;
		font-size: 0.9rem;
	}
	.error {
		color: #b00020;
	}
</style>
