<!--
  The files of the queued exports of who is logged in. Published by ptah:install; yours to edit.
-->
<script setup lang="ts">
import { PtahExportsPanel } from '@ptah-ui/kit/vue';
import PtahShell from '../../ptah/PtahShell.vue';

defineOptions({ layout: PtahShell });
defineProps<{ locale?: string }>();
</script>

<template>
    <PtahExportsPanel :locale="locale" />
</template>
