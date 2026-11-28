<script lang="ts">
	import Icon from './Icon.svelte';

	let { size = 'sm' }: { size?: 'sm' | 'lg' } = $props();
</script>

<span class="mark {size}"><Icon name="cloud" size={size === 'lg' ? 28 : 18} /></span>

<style>
	.mark {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		background: var(--accent);
		color: var(--accent-text);
		flex: none;
	}
	.mark :global(path) {
		stroke-width: 2.2;
	}
	.sm {
		width: 28px;
		height: 28px;
		border-radius: 8px;
	}
	.lg {
		width: 48px;
		height: 48px;
		border-radius: 14px;
	}
</style>
