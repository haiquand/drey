<script lang="ts">
	import { Badge } from '$lib/components/ui/badge';
	import { i18n } from '$lib/i18n/index.svelte';
	import { activityRunKind, type ActivityRunItem } from './activity';

	let { item, class: className = '' }: { item: ActivityRunItem; class?: string } = $props();

	const kind = $derived(activityRunKind(item));
	const labelKey = $derived.by(() => {
		switch (kind) {
			case 'job':
				return 'activity.runs.kind.job' as const;
			case 'backup':
				return 'activity.runs.kind.backup' as const;
			case 'check':
				return 'activity.runs.kind.check' as const;
			case 'forget':
				return 'activity.runs.kind.forget' as const;
			case 'restore':
				return 'activity.runs.kind.restore' as const;
			default:
				return 'activity.runs.kind.other' as const;
		}
	});
</script>

<Badge
	variant="outline"
	class="h-auto rounded-full border-border bg-muted/50 px-2 py-0.5 text-[10px] font-medium text-muted-foreground {className}"
>
	{i18n.t(labelKey)}
</Badge>
