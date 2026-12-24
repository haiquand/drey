<script lang="ts">
	import { untrack } from 'svelte';
	import * as Alert from '$lib/components/ui/alert';
	import { Button } from '$lib/components/ui/button';
	import * as Dialog from '$lib/components/ui/dialog';
	import { Input } from '$lib/components/ui/input';
	import { Label } from '$lib/components/ui/label';
	import { i18n } from '$lib/i18n/index.svelte';
	import { createSnapshotsApi } from '$lib/snapshots/client';
	import {
		planRestore,
		restoreErrorFeedback,
		restorePlanErrorCode,
		restoreTargetErrorCode,
		type RestoreErrorCode,
		type SnapshotListItem,
		type SnapshotsApi
	} from '$lib/snapshots/flow';

	interface Props {
		open?: boolean;
		repoId: string;
		snapshot: SnapshotListItem | null;
		api?: SnapshotsApi;
		onStarted?: (target: string) => void;
	}

	let {
		open = $bindable(false),
		repoId,
		snapshot,
		api = createSnapshotsApi(),
		onStarted
	}: Props = $props();

	let target = $state('');
	let error = $state<string | null>(null);
	let message = $state<string | null>(null);
	let busy = $state(false);
	let lastKey = '';

	$effect(() => {
		const key = open && snapshot ? snapshot.id : '';
		if (key === lastKey) return;
		lastKey = key;
		if (!key) return;
		untrack(() => {
			target = snapshot?.backup_name ? `/tmp/restore-${snapshot.short_id}` : '';
			error = null;
			message = null;
			busy = false;
		});
	});

	function restoreErrorText(code: RestoreErrorCode): string {
		switch (code) {
			case 'noSnapshot':
				return i18n.t('snapshots.restore.errors.noSnapshot');
			case 'targetRequired':
				return i18n.t('snapshots.restore.errors.targetRequired');
			case 'targetControl':
				return i18n.t('snapshots.restore.errors.targetControl');
			case 'targetAbsolute':
				return i18n.t('snapshots.restore.errors.targetAbsolute');
			case 'targetParent':
				return i18n.t('snapshots.restore.errors.targetParent');
		}
	}

	async function submit(event: SubmitEvent): Promise<void> {
		event.preventDefault();
		if (!snapshot) return;
		const errorCode = restorePlanErrorCode({ snapshotId: snapshot.id, target });
		if (errorCode) {
			error = restoreErrorText(errorCode);
			return;
		}
		const planning = planRestore({ snapshotId: snapshot.id, target });
		if (!planning.ok) {
			error = i18n.t('snapshots.restore.failed');
			return;
		}
		busy = true;
		error = null;
		message = null;
		try {
			await api.startRestore(repoId, planning.plan.payload);
			message = i18n.t('snapshots.restore.started', { target: planning.plan.payload.target });
			onStarted?.(planning.plan.payload.target);
			open = false;
		} catch (caught) {
			error = restoreErrorFeedback(caught, (key, params) => i18n.t(key, params));
		} finally {
			busy = false;
		}
	}

	function validateOnInput(): void {
		if (!error) return;
		const code = restoreTargetErrorCode(target);
		error = code ? restoreErrorText(code) : null;
	}
</script>

<Dialog.Root bind:open>
	<Dialog.Content class="sm:max-w-md">
		<Dialog.Header>
			<Dialog.Title>
				{snapshot
					? i18n.t('snapshots.restore.title', { id: snapshot.short_id })
					: i18n.t('snapshots.restore.titleGeneric')}
			</Dialog.Title>
			<Dialog.Description>{i18n.t('snapshots.restore.description')}</Dialog.Description>
		</Dialog.Header>

		<form class="space-y-4" onsubmit={submit}>
			<div class="space-y-2">
				<Label for="snapshot-restore-target">{i18n.t('snapshots.restore.targetLabel')}</Label>
				<Input
					id="snapshot-restore-target"
					bind:value={target}
					oninput={validateOnInput}
					placeholder="/tmp/restore-snapshot"
					autocomplete="off"
					spellcheck={false}
					class="font-mono text-xs"
					required
				/>
				<p class="text-[11px] text-muted-foreground">{i18n.t('snapshots.restore.hint')}</p>
			</div>

			<div class="space-y-2">
				<span class="text-xs font-medium">{i18n.t('snapshots.restore.scopeLabel')}</span>
				<div
					class="flex items-center gap-2 rounded-full border border-border bg-muted/40 px-4 py-2 text-xs"
				>
					<span class="size-2 rounded-full bg-primary" aria-hidden="true"></span>
					<span>{i18n.t('snapshots.restore.scopeFull')}</span>
				</div>
				<p class="text-[11px] text-muted-foreground">
					{i18n.t('snapshots.restore.scopeHint')}
				</p>
			</div>

			{#if error}
				<Alert.Root variant="destructive">
					<Alert.Title>{i18n.t('snapshots.restore.errorTitle')}</Alert.Title>
					<Alert.Description>{error}</Alert.Description>
				</Alert.Root>
			{/if}
			{#if message}
				<Alert.Root>
					<Alert.Title>{i18n.t('snapshots.restore.queuedTitle')}</Alert.Title>
					<Alert.Description>{message}</Alert.Description>
				</Alert.Root>
			{/if}

			<Dialog.Footer>
				<Button type="button" variant="outline" disabled={busy} onclick={() => (open = false)}>
					{i18n.t('common.cancel')}
				</Button>
				<Button type="submit" disabled={busy || !snapshot || !target.trim()}>
					{busy ? i18n.t('snapshots.restore.starting') : i18n.t('snapshots.restore.confirm')}
				</Button>
			</Dialog.Footer>
		</form>
	</Dialog.Content>
</Dialog.Root>
