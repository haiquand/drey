<script lang="ts">
	import { i18n } from '$lib/i18n/index.svelte';
	import {
		syncStatusKey,
		type GitSync
	} from '$lib/syncs/flow';
	import { cn } from '$lib/utils';

	interface Props {
		sync: Pick<GitSync, 'last_status' | 'enabled'>;
		class?: string;
	}

	let { sync, class: className = '' }: Props = $props();

	type Tone = 'success' | 'warning' | 'danger' | 'muted';

	const state = $derived.by(() => {
		if (!sync.enabled) {
			return { key: 'gitops.status.disabled' as const, tone: 'muted' as Tone };
		}
		const status = (sync.last_status ?? '').trim().toLowerCase();
		const tone: Tone =
			status === 'succeeded'
				? 'success'
				: status === 'pending_approval'
					? 'warning'
					: status === 'failed'
						? 'danger'
						: 'muted';
		return { key: syncStatusKey(status), tone };
	});

	const toneClass: Record<Tone, string> = {
		success:
			'border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-800/60 dark:bg-emerald-950/40 dark:text-emerald-300',
		warning:
			'border-amber-200 bg-amber-50 text-amber-700 dark:border-amber-800/60 dark:bg-amber-950/40 dark:text-amber-300',
		danger:
			'border-rose-200 bg-rose-50 text-rose-700 dark:border-rose-800/60 dark:bg-rose-950/40 dark:text-rose-300',
		muted: 'border-border bg-muted text-muted-foreground'
	};

	const dotClass: Record<Tone, string> = {
		success: 'bg-emerald-500',
		warning: 'bg-amber-500',
		danger: 'bg-rose-500',
		muted: 'bg-muted-foreground/60'
	};
</script>

<span
	class={cn(
		'inline-flex items-center gap-1.5 whitespace-nowrap rounded-full border px-2.5 py-0.5 text-[11px] font-medium',
		toneClass[state.tone],
		className
	)}
>
	<span class={cn('size-1.5 rounded-full', dotClass[state.tone])} aria-hidden="true"></span>
	{i18n.t(state.key)}
</span>
