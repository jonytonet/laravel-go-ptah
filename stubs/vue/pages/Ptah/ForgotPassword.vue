<!--
  The page that asks for the link to change the password. The rules are on the server (/ptah/api/auth). Published by ptah:install; yours to edit.
-->
<script setup lang="ts">
import { PtahForgotPassword, preloadAnswers } from '@ptah-ui/kit/vue';
import '@ptah-ui/kit/ui.css';

const props = defineProps<{ answers?: unknown; locale?: string }>();
// The answer of GET auth/config that came with the page: its notices only appear once.
preloadAnswers(props.answers);
</script>

<template>
    <PtahForgotPassword :locale="locale" />
</template>
