import { createStore } from 'vuex'

export default createStore({
    state: {
        selectedKeys: [],
        activeKey: '/index',
        tabs: [
            {
                title: '首页',
                key: '/index'
            }

        ],
        users: {},
        perms: [],
        // 用户角色列表
        role_codes: [],
    },
    getters: {},
    mutations: {
        add_tab: (state, tab) => {
            // 这些页面的 query 只用于页内定位或一次性预填，变化时复用当前页面的工作台标签。
            const pagePath = tab.key.split(/[?#]/)[0]
            const workspaceTab = [
                '/assets/service-tree/index', '/monitor/logging/center', '/monitor/notification/maintenance'
            ].includes(pagePath)
            //如果点击的菜单，已经是active的tab,则直接返回
            //查看是否已经存在
            let flag = state.tabs.findIndex(e => {
                return e.key == tab.key || (workspaceTab && e.key.split(/[?#]/)[0] === pagePath);
            })
            if (flag === -1) {
                //不存在，则添加
                state.tabs.push(
                    {
                        title: tab.title,
                        key: tab.key
                    }
                );
            } else if (workspaceTab) {
                state.tabs[flag] = { title: tab.title, key: tab.key };
            }
            state.activeKey = tab.key;
            // 标签保留完整定位地址；侧栏菜单键只有路径，不能带节点 query 或 hash。
            state.selectedKeys = [pagePath];

        },
        remove_tab: (state, targetKey) => {
            
                let lastIndex = 0;
                state.tabs.forEach((tab, i) => {
                    if (tab.key === targetKey) {
                        // 表示删除的那个tab的前面一个的tab的key的index
                        lastIndex = i - 1;
                    }
                });
                //   删除被删除的key
                state.tabs = state.tabs.filter(tab => tab.key !== targetKey);
                //如果被删除的那个正好和活动的tab是同一个，且lastindex存在，则选择被删的的tab的前一个tab
                if (state.tabs.length && state.activeKey === targetKey) {
                    if (lastIndex >= 0) {
                        state.activeKey = state.tabs[lastIndex].key;
                    } else {
                        //否则选择第一个作为活动tab
                        state.activeKey = state.tabs[0].key;
                    }
                }
           
            
        },
        reset_tab: (state,tab) => {
            state.activeKey = tab.key;
            state.tabs = [
                {
                    'title': tab.title,
                    'key': tab.key
                }
            ];
            
        },
        close_all_tabs: (state) => {
            state.activeKey = '/index';
            state.selectedKeys = ['/index'];
            state.tabs = [
                {
                    title: '首页',
                    key: '/index'
                }
            ];
        },
        //左边menu用的
        set_selectedKeys:(state,selectedKeys) => {
            state.selectedKeys = [selectedKeys];
        }
        ,
        add_user:(state,user) => {
            state.user = user
        },
        clear_user:()=>{
            state.user = {}
        },
        add_perms:(state,perms) => {
            // 本地会话不存在时读取结果可能为 null，权限状态始终保持数组。
            state.perms = Array.isArray(perms) ? perms : []
        },
        clear_perms:()=>{
            state.perms = []
        },
        add_role_codes:(state,role_codes) => {
            state.role_codes = Array.isArray(role_codes) ? role_codes : []
        },
        clear_role_codes:()=>{
            state.role_codes = []
        },
    },
    actions: {},
    modules: {}
})
