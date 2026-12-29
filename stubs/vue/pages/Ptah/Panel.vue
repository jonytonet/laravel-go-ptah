<!--
  The page of a panel: a screen of cards that a plugin fills, such as the health of the application.
  Published by ptah:install; yours to edit.
-->
<script setup lang="ts">
import { computed } from 'vue';
import { PtahPageHead, PtahPanel, words } from '@ptah-ui/kit/vue';
import PtahShell from '../../ptah/PtahShell.vue';

defineOptions({ layout: PtahShell });
const props = defineProps<{ screen: string; title: string; locale?: string }>();
const crumbs = computed(() => [{ label: words(props.locale).dashboard, url: '/dashboard' }, { label: props.title }]);
</script>

<template>
    <PtahPageHead v-if="title" :title="title" :crumbs="crumbs" />
    <PtahPanel :key="screen" :screen="screen" :locale="locale" />
</template>
