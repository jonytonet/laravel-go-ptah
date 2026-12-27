<!--
  The dashboard: the widgets of ptah.New().Widgets(...), or the four default cards.
  Published by ptah:install; yours to edit.
-->
<script setup lang="ts">
import { PtahDashboard } from '@ptah-ui/kit/vue';
import PtahShell from '../../ptah/PtahShell.vue';

defineOptions({ layout: PtahShell });
const props = defineProps<{ title?: string; locale?: string }>();
if (typeof document !== 'undefined' && props.title) {
    document.title = props.title;
}
</script>

<template>
    <PtahDashboard :locale="locale" />
</template>
