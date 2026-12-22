<script lang="ts">
	import { page } from '$app/state';
	import BackupEditor from '$lib/components/backups/BackupEditor.svelte';

	const backupId = $derived(page.params.id ?? '');
</script>

{#key backupId}
	<BackupEditor mode="config" {backupId} />
{/key}
