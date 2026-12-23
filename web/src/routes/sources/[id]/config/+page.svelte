<script lang="ts">
	import { page } from '$app/state';
	import SourceEditor from '../../SourceEditor.svelte';

	const sourceId = $derived(page.params.id ?? '');
</script>

{#key sourceId}
	<SourceEditor mode="config" {sourceId} />
{/key}
