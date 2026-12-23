<script lang="ts">
	import * as AlertDialog from '$lib/components/ui/alert-dialog';
	import * as Alert from '$lib/components/ui/alert';
	import { Button } from '$lib/components/ui/button';
	import { i18n } from '$lib/i18n/index.svelte';
	import type { RepoToken } from '$lib/repositories/flow';

	interface Props {
		open?: boolean;
		token: RepoToken | null;
		repositoryName: string;
		isLastActive: boolean;
		busy?: boolean;
		error?: string | null;
		onConfirm: () => void | Promise<void>;
	}

	let {
		open = $bindable(false),
		token,
		repositoryName,
		isLastActive,
		busy = false,
		error = null,
		onConfirm
	}: Props = $props();
</script>

<AlertDialog.Root bind:open>
	<AlertDialog.Content class="sm:max-w-md">
		<AlertDialog.Header>
			<AlertDialog.Title>
				{token
					? i18n.t('repositories.revoke.title', { name: token.name })
					: i18n.t('repositories.revoke.titleGeneric')}
			</AlertDialog.Title>
			<AlertDialog.Description>
				{i18n.t('repositories.revoke.description')}
			</AlertDialog.Description>
		</AlertDialog.Header>

		<div class="space-y-3">
			{#if isLastActive && token}
				<div
					class="rounded-2xl border border-amber-300 bg-amber-50/80 px-4 py-3 text-xs text-amber-900 dark:border-amber-800 dark:bg-amber-950/40 dark:text-amber-200"
				>
					{i18n.t('repositories.revoke.lastWarning', { repo: repositoryName })}
				</div>
			{/if}
			{#if error}
				<Alert.Root variant="destructive">
					<Alert.Title>{i18n.t('repositories.revoke.errorTitle')}</Alert.Title>
					<Alert.Description>{error}</Alert.Description>
				</Alert.Root>
			{/if}
		</div>

		<AlertDialog.Footer>
			<AlertDialog.Cancel variant="outline" disabled={busy}>
				{i18n.t('common.cancel')}
			</AlertDialog.Cancel>
			<Button
				variant="destructive"
				class="rounded-full bg-rose-600 text-white hover:bg-rose-700"
				disabled={busy || !token}
				onclick={() => void onConfirm()}
			>
				{busy ? i18n.t('repositories.revoke.working') : i18n.t('repositories.revoke.confirm')}
			</Button>
		</AlertDialog.Footer>
	</AlertDialog.Content>
</AlertDialog.Root>
