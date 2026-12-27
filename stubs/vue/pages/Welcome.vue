<!--
  The home page: the Welcome of the skeleton, in Vue. Its text follows the language of <html lang>.
-->
<script setup lang="ts">
import '@ptah-ui/kit/ui.css';
import { words } from '@ptah-ui/kit/vue';

const t = words();
</script>

<template>
    <main style="min-height: 100vh; display: grid; place-items: center; font-family: system-ui, sans-serif">
        <div style="text-align: center">
            <h1 style="font-size: 2rem; font-weight: 600">Laravel for Go + ptah (Vue)</h1>
            <p style="margin-top: 0.75rem"><a href="/login" style="text-decoration: underline">{{ t.signIn }}</a></p>
        </div>
    </main>
</template>
