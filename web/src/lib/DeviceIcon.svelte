<script lang="ts">
	import type { DeviceKind } from './api';
	import Icon from './Icon.svelte';

	let { kind, size = 20 }: { kind: DeviceKind | string; size?: number } = $props();
</script>

<Icon name={kind === 'mobile' ? 'phone' : kind === 'cli' ? 'terminal' : 'laptop'} {size} />
