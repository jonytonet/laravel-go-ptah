<!--
  The page of every ptah screen: the listing, the form, and the rest come from the API, by the key
  of the screen. Published by ptah:install; yours to edit.
-->
<script setup lang="ts">
import { computed } from 'vue';
import { PtahCrud, PtahPageHead, words } from '@ptah-ui/kit/vue';
import PtahShell from '../../ptah/PtahShell.vue';

defineOptions({ layout: PtahShell });
const props = defineProps<{ screen: string; title: string; locale?: string }>();
const crumbs = computed(() => [{ label: words(props.locale).dashboard, url: '/dashboard' }, { label: props.title }]);
</script>

<template>
    <PtahPageHead v-if="title" :title="title" :crumbs="crumbs" />
    <!-- instant: the last listing this tab saw appears at once, and is then refreshed. -->
    <PtahCrud :key="screen" :screen="screen" :locale="locale" instant />
</template>
