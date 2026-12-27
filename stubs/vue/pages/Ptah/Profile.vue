<!--
  The profile of who is logged in, in the ptah layout. Published by ptah:install; yours to edit.
-->
<script setup lang="ts">
import { PtahApi, PtahPageHead, PtahProfile, words } from '@ptah-ui/kit/vue';
import PtahShell from '../../ptah/PtahShell.vue';

defineOptions({ layout: PtahShell });
const props = defineProps<{ locale?: string }>();
const api = new PtahApi();
const t = words(props.locale);
</script>

<template>
    <PtahPageHead :title="t.profileTitle" :subtitle="t.profileSubtitle" />
    <PtahProfile :api="api" :locale="locale" />
</template>
