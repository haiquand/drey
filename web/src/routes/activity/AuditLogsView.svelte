<script lang="ts">
	import { onMount } from 'svelte';
	import * as Alert from '$lib/components/ui/alert';
	import Badge from '$lib/components/Badge.svelte';
	import { Button } from '$lib/components/ui/button';
	import * as Card from '$lib/components/ui/card';
	import { preferences } from '$lib/preferences.svelte';
	import { createSyncsApi } from '$lib/syncs/client';
	import {
		auditStatusMeta,
		describeError,
		formatAuditDetail,
		formatAuditDuration,
		type AuditLog
	} from '$lib/syncs/flow';

	const api = createSyncsApi();
	let audits = $state<AuditLog[]>([]);
	let loading = $state(false);
	let error = $state<string | null>(null);
	let seq = 0;

	onMount(() => {
		void load();
	});

	async function load(): Promise<void> {
		const current = ++seq;
		loading = true;
		error = null;
		try {
			const list = await api.listAudits({ limit: 100 });
			if (current !== seq) return;
			audits = list;
		} catch (caught) {
			if (current !== seq) return;
			error = describeError(caught);
		} finally {
			if (current === seq) loading = false;
		}
	}

</script>

<Card.Root class="overflow-hidden">
	<Card.Header class="flex flex-row flex-wrap items-center justify-between gap-3">
		<div>
			<Card.Title class="text-sm">Audit Logs</Card.Title>
			<p class="mt-1 text-xs text-muted-foreground">
				Unified control-plane audit trail across settings, credentials, GitOps, backups and jobs.
			</p>
		</div>
		<Button variant="outline" size="sm" disabled={loading} onclick={() => void load()}>
			{loading ? 'Refreshing…' : 'Refresh'}
		</Button>
	</Card.Header>
	<Card.Content class="p-0">
		{#if error}
			<div class="p-4">
				<Alert.Root variant="destructive">
					<Alert.Title>Audit log unavailable</Alert.Title>
					<Alert.Description>{error}</Alert.Description>
				</Alert.Root>
			</div>
		{:else if loading && audits.length === 0}
			<p class="p-5 text-sm text-muted-foreground">Loading audit records…</p>
		{:else if audits.length === 0}
			<div class="m-5 rounded-2xl border border-dashed border-border p-8 text-center">
				<p class="text-sm font-medium">No audit records yet</p>
				<p class="mt-1 text-xs text-muted-foreground">
					Administrative actions and maintenance operations will appear here.
				</p>
			</div>
		{:else}
			<div class="overflow-x-auto">
				<table class="w-full min-w-[64rem] text-left text-sm">
					<caption class="sr-only">Audit logs</caption>
					<thead class="bg-muted/40 text-xs uppercase tracking-wide text-muted-foreground">
						<tr class="border-b border-border">
							<th scope="col" class="px-4 py-2.5 font-medium">Timestamp</th>
							<th scope="col" class="px-4 py-2.5 font-medium">Actor</th>
							<th scope="col" class="px-4 py-2.5 font-medium">Action</th>
							<th scope="col" class="px-4 py-2.5 font-medium">Resource</th>
							<th scope="col" class="px-4 py-2.5 font-medium">Trigger</th>
							<th scope="col" class="px-4 py-2.5 font-medium">Status</th>
							<th scope="col" class="px-4 py-2.5 font-medium">Duration</th>
							<th scope="col" class="px-4 py-2.5 font-medium">Detail</th>
						</tr>
					</thead>
					<tbody>
						{#each audits as audit (audit.id)}
							{@const status = auditStatusMeta(audit.status)}
							<tr class="border-b border-border align-top last:border-0">
								<td class="whitespace-nowrap px-4 py-3 text-xs tabular-nums text-muted-foreground">
									{preferences.formatTimestamp(audit.created_at, {
										absolute: preferences.prefs.time_display === 'absolute'
									})}
								</td>
								<td class="px-4 py-3 text-xs">{audit.actor || '—'}</td>
								<td class="px-4 py-3 font-mono text-xs">{audit.action}</td>
								<td class="px-4 py-3 text-xs">
									<p class="font-medium">{audit.resource_name || audit.resource_type || '—'}</p>
									<p class="font-mono text-[11px] text-muted-foreground">{audit.resource_type}</p>
								</td>
								<td class="px-4 py-3">
									<Badge variant="muted">{audit.trigger || '—'}</Badge>
								</td>
								<td class="px-4 py-3">
									<Badge variant={status.tone}>{status.label}</Badge>
								</td>
								<td class="whitespace-nowrap px-4 py-3 text-xs tabular-nums text-muted-foreground">
									{formatAuditDuration(audit.duration_ms)}
								</td>
								<td class="max-w-sm px-4 py-3 text-xs">
									{#if audit.error_msg}
										<p class="break-words text-rose-600 dark:text-rose-400">{audit.error_msg}</p>
									{/if}
									<p class="break-words font-mono text-[11px] text-muted-foreground">
										{formatAuditDetail(audit.detail)}
									</p>
								</td>
							</tr>
						{/each}
					</tbody>
				</table>
			</div>
		{/if}
	</Card.Content>
</Card.Root>
