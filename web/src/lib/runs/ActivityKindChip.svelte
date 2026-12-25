<script lang="ts">
	import { Badge } from '$lib/components/ui/badge';
	import { i18n } from '$lib/i18n/index.svelte';
	import { activityRunKind, activityRunKindLabelKey, type ActivityRunItem } from './activity';

	let { item, class: className = '' }: { item: ActivityRunItem; class?: string } = $props();

	const labelKey = $derived(activityRunKindLabelKey(activityRunKind(item)));
</script>

<Badge
	variant="outline"
	class="h-auto rounded-full border-border bg-muted/50 px-2 py-0.5 text-[10px] font-medium text-muted-foreground {className}"
>
	{i18n.t(labelKey)}
</Badge>
