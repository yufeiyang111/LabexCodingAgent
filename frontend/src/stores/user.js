import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { authApi } from '@/api'
import { clearWorkspacePrefetch } from '@/composables/workspacePrefetchCache'

export const useUserStore = defineStore('user', () => {
  const token = ref(localStorage.getItem('token') || '')
  const userInfo = ref(JSON.parse(localStorage.getItem('userInfo') || 'null'))

  const isLoggedIn = computed(() => !!token.value)

  async function login(form) {
    const response = await authApi.login(form)
    setSession(response.data)
    return response.data
  }

  async function register(form) {
    const response = await authApi.register(form)
    setSession(response.data)
    return response.data
  }

  async function inviteRegister(form) {
    const response = await authApi.inviteRegister(form)
    setSession(response.data)
    return response.data
  }

  async function getUserInfo() {
    const response = await authApi.getUserInfo()
    userInfo.value = response.data
    localStorage.setItem('userInfo', JSON.stringify(response.data))
    return response.data
  }

  function setSession(data) {
    token.value = data.token
    userInfo.value = data.userInfo
    localStorage.setItem('token', data.token)
    localStorage.setItem('userInfo', JSON.stringify(data.userInfo))
  }

  function logout() {
    token.value = ''
    userInfo.value = null
    localStorage.removeItem('token')
    localStorage.removeItem('userInfo')
    // 预取缓存里是上一个账号的响应，换账号后必须清掉。
    clearWorkspacePrefetch()
  }

  return {
    token,
    userInfo,
    isLoggedIn,
    login,
    register,
    inviteRegister,
    getUserInfo,
    logout
  }
})
