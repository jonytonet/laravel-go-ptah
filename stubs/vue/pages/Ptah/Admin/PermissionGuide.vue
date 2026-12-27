<!--
  An administration screen, in the ptah layout. It only answers when its module is on, and the
  server checks who may open it. Published by ptah:install; yours to edit.
-->
<script setup lang="ts">
import { PtahPermissionGuide } from '@ptah-ui/kit/vue';
import PtahShell from '../../../ptah/PtahShell.vue';

defineOptions({ name: 'PermissionGuide', layout: PtahShell });
const props = defineProps<{ title?: string; locale?: string }>();
if (typeof document !== 'undefined' && props.title) {
    document.title = props.title;
}
</script>

<template>
    <PtahPermissionGuide :locale="locale" />
</template>
