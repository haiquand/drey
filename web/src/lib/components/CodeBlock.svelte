<script lang="ts">
	import { CodeBlock } from '$lib/components/ui/code-block';

	interface Props {
		code: string;
		language?: string;
		title?: string;
		value?: string;
		class?: string;
	}

	let { code = '', language = '', title = '', value = '', class: className = '' }: Props = $props();
	const content = $derived(code || value);
</script>

<CodeBlock code={content} {language} {title} class={className} />
