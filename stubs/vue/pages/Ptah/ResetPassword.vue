<!--
  The page of the link that arrives by email. Published by ptah:install; yours to edit.
-->
<script setup lang="ts">
import { PtahResetPassword, preloadAnswers } from '@ptah-ui/kit/vue';
import '@ptah-ui/kit/ui.css';

const props = defineProps<{ token: string; email?: string; answers?: unknown; locale?: string }>();
preloadAnswers(props.answers);
</script>

<template>
    <PtahResetPassword :token="token" :email="email ?? ''" :locale="locale" />
</template>
