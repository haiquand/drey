<script lang="ts">
	import { toast } from 'svelte-sonner';
	import * as AlertDialog from '$lib/components/ui/alert-dialog';
	import { Button } from '$lib/components/ui/button';
	import { auth } from '$lib/auth.svelte';
	import { i18n } from '$lib/i18n/index.svelte';

	let { open = $bindable(false) }: { open?: boolean } = $props();
	let busy = $state(false);

	async function confirmLogout(): Promise<void> {
		if (busy) return;
		busy = true;
		try {
			await auth.logout();
			open = false;
			toast.success(i18n.t('settings.account.toastLoggedOut'));
		} finally {
			busy = false;
		}
	}
</script>

<AlertDialog.Root bind:open>
	<AlertDialog.Content class="sm:max-w-md">
		<AlertDialog.Header>
			<AlertDialog.Title>{i18n.t('settings.account.logoutTitle')}</AlertDialog.Title>
			<AlertDialog.Description>
				{i18n.t('settings.account.logoutDesc')}
			</AlertDialog.Description>
		</AlertDialog.Header>
		<AlertDialog.Footer>
			<AlertDialog.Cancel variant="outline" disabled={busy}>
				{i18n.t('common.cancel')}
			</AlertDialog.Cancel>
			<Button
				type="button"
				variant="destructive"
				disabled={busy}
				onclick={() => void confirmLogout()}
			>
				{busy ? i18n.t('common.loading') : i18n.t('settings.account.logoutConfirm')}
			</Button>
		</AlertDialog.Footer>
	</AlertDialog.Content>
</AlertDialog.Root>
