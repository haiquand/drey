<script lang="ts">
	import * as AlertDialog from '$lib/components/ui/alert-dialog';
	import { Button } from '$lib/components/ui/button';
	import { i18n } from '$lib/i18n/index.svelte';

	interface Props {
		open?: boolean;
		uiCount: number;
		gitopsCount: number;
		busy?: boolean;
		onConfirm: () => Promise<void> | void;
	}

	let { open = $bindable(false), uiCount, gitopsCount, busy = false, onConfirm }: Props = $props();
</script>

<AlertDialog.Root bind:open>
	<AlertDialog.Content class="rounded-3xl sm:max-w-md">
		<AlertDialog.Header>
			<AlertDialog.Title>{i18n.t('backups.pauseDialog.title')}</AlertDialog.Title>
			<AlertDialog.Description>
				{i18n.t('backups.pauseDialog.description')}
			</AlertDialog.Description>
		</AlertDialog.Header>

		<div class="space-y-2 rounded-2xl border border-border bg-muted/40 p-4 text-sm">
			<p class="tabular-nums">{i18n.t('backups.pauseDialog.uiCount', { n: uiCount })}</p>
			<p class="tabular-nums text-muted-foreground">
				{i18n.t('backups.pauseDialog.gitopsCount', { n: gitopsCount })}
			</p>
		</div>

		<AlertDialog.Footer>
			<AlertDialog.Cancel variant="outline" class="rounded-full">
				{i18n.t('common.cancel')}
			</AlertDialog.Cancel>
			<Button
				type="button"
				class="rounded-full bg-amber-600 text-white hover:bg-amber-700"
				disabled={busy}
				onclick={() => void onConfirm()}
			>
				{i18n.t('backups.pauseDialog.confirm')}
			</Button>
		</AlertDialog.Footer>
	</AlertDialog.Content>
</AlertDialog.Root>
