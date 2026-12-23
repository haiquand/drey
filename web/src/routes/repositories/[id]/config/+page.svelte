<script lang="ts">
	import { page } from '$app/state';
	import RepositoryEditor from '../../RepositoryEditor.svelte';

	const repositoryId = $derived(page.params.id ?? '');
</script>

{#key repositoryId}
	<RepositoryEditor mode="config" {repositoryId} />
{/key}
