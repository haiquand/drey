<script lang="ts">
	import Alert from '$lib/components/Alert.svelte';
	import Badge from '$lib/components/Badge.svelte';
	import Button from '$lib/components/Button.svelte';
	import Dialog from '$lib/components/Dialog.svelte';
	import {
		auditStatusMeta,
		formatAuditDetail,
		formatAuditDuration,
		formatSyncTimestamp,
		type AuditLog,
		type AuditScope,
		type GitSync
	} from '$lib/syncs/flow';

	interface Props {
		open?: boolean;
		sync?: GitSync | null;
		audits?: AuditLog[];
		loading?: boolean;
		error?: string | null;
		scope?: AuditScope;
		onLoadSync?: () => void | Promise<void>;
		onLoadAll?: () => void | Promise<void>;
	}

	let {
		open = $bindable(false),
		sync = null,
		audits = [],
		loading = false,
		error = null,
		scope = 'sync',
		onLoadSync,
		onLoadAll
	}: Props = $props();

	function toggleScope(checked: boolean): void {
		if (checked) {
			void onLoadAll?.();
		} else {
			void onLoadSync?.();
		}
	}

	function refresh(): void {
		if (scope === 'all') void onLoadAll?.();
		else void onLoadSync?.();
	}
</script>

<Dialog
	bind:open
	maxWidth="max-w-5xl"
	title={sync ? `Audit history — ${sync.name}` : 'Audit history'}
	description="GitOps plan, apply, webhook and rotation records. Secrets are never included in audit details."
>
	<div class="space-y-4">
		<div class="flex flex-wrap items-center justify-between gap-3">
			<label class="flex items-center gap-2 text-sm">
				<input
					type="checkbox"
					checked={scope === 'all'}
					onchange={(event) => toggleScope(event.currentTarget.checked)}
					class="h-4 w-4 rounded border-slate-300 text-indigo-600 focus:ring-indigo-500"
				/>
				All platform audits
				<span class="text-xs text-slate-500 dark:text-slate-400">
					({scope === 'all' ? 'GET /api/v1/audits' : 'selected sync only'})
				</span>
			</label>
			<Button variant="outline" size="sm" disabled={loading} onclick={refresh}>
				{loading ? 'Refreshing…' : 'Refresh'}
			</Button>
		</div>

		{#if error}
			<Alert variant="error" title="Cannot load audits">{error}</Alert>
		{:else if loading && audits.length === 0}
			<p class="rounded-xl border border-slate-200 p-6 text-sm text-slate-500 dark:border-slate-800 dark:text-slate-400">
				Loading audit records…
			</p>
		{:else if audits.length === 0}
			<p class="rounded-xl border border-dashed border-slate-300 p-6 text-center text-sm text-slate-500 dark:border-slate-700 dark:text-slate-400">
				No audit records found.
			</p>
		{:else}
			<div class="max-h-[28rem] overflow-auto rounded-xl border border-slate-200 dark:border-slate-800">
				<table class="w-full min-w-[64rem] text-left text-sm">
					<caption class="sr-only">Audit history</caption>
					<thead class="sticky top-0 bg-slate-50 text-xs uppercase tracking-wide text-slate-500 dark:bg-slate-900 dark:text-slate-400">
						<tr class="border-b border-slate-200 dark:border-slate-800">
							<th scope="col" class="px-3 py-2 font-medium">Timestamp</th>
							<th scope="col" class="px-3 py-2 font-medium">Actor</th>
							<th scope="col" class="px-3 py-2 font-medium">Action</th>
							<th scope="col" class="px-3 py-2 font-medium">Resource</th>
							<th scope="col" class="px-3 py-2 font-medium">Trigger</th>
							<th scope="col" class="px-3 py-2 font-medium">Status</th>
							<th scope="col" class="px-3 py-2 font-medium">Duration</th>
							<th scope="col" class="px-3 py-2 font-medium">Detail</th>
						</tr>
					</thead>
					<tbody>
						{#each audits as audit (audit.id)}
							{@const status = auditStatusMeta(audit.status)}
							<tr class="border-b border-slate-100 align-top last:border-0 dark:border-slate-800/60">
								<td class="whitespace-nowrap px-3 py-2.5 text-xs text-slate-500 dark:text-slate-400">
									{formatSyncTimestamp(audit.created_at)}
								</td>
								<td class="px-3 py-2.5 text-xs">{audit.actor}</td>
								<td class="px-3 py-2.5 font-mono text-xs">{audit.action}</td>
								<td class="px-3 py-2.5 text-xs">
									<p class="font-medium">{audit.resource_name || audit.resource_id || '—'}</p>
									<p class="font-mono text-[11px] text-slate-500 dark:text-slate-400">
										{audit.resource_type}{audit.resource_id ? `/${audit.resource_id}` : ''}
									</p>
								</td>
								<td class="px-3 py-2.5 text-xs">
									<Badge variant="muted">{audit.trigger}</Badge>
								</td>
								<td class="px-3 py-2.5">
									<Badge variant={status.tone}>{status.label}</Badge>
								</td>
								<td class="whitespace-nowrap px-3 py-2.5 text-xs text-slate-500 dark:text-slate-400">
									{formatAuditDuration(audit.duration_ms)}
								</td>
								<td class="max-w-sm px-3 py-2.5 text-xs">
									{#if audit.error_msg}
										<p class="break-words text-rose-700 dark:text-rose-300">{audit.error_msg}</p>
									{/if}
									<p class="break-all font-mono text-[11px] text-slate-500 dark:text-slate-400">
										{formatAuditDetail(audit.detail)}
									</p>
								</td>
							</tr>
						{/each}
					</tbody>
				</table>
			</div>
		{/if}
	</div>
</Dialog>
