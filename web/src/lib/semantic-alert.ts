// Semantic color overrides for shadcn Alert.Root, restoring the tone of the
// retired hand-written Alert wrapper (success/warning/info/error).
export const semanticAlertClass = {
	success:
		'border-emerald-200 bg-emerald-50 text-emerald-900 [&_[data-slot=alert-description]]:text-inherit dark:border-emerald-500/30 dark:bg-emerald-500/10 dark:text-emerald-200',
	warning:
		'border-amber-200 bg-amber-50 text-amber-900 [&_[data-slot=alert-description]]:text-inherit dark:border-amber-500/30 dark:bg-amber-500/10 dark:text-amber-200',
	info:
		'border-sky-200 bg-sky-50 text-sky-900 [&_[data-slot=alert-description]]:text-inherit dark:border-sky-500/30 dark:bg-sky-500/10 dark:text-sky-200'
} as const;
