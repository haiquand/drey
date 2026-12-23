<script lang="ts">
	import { page } from '$app/state';
	import SyncForm from '../../SyncForm.svelte';

	const syncId = $derived(page.params.id ?? '');
</script>

{#key syncId}
	<SyncForm mode="config" {syncId} />
{/key}
