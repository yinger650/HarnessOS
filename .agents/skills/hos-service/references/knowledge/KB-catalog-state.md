# KB-catalog-state 无效业务状态导致目录停止渲染

## 适用范围

B06、T48。首版 React 目录接收形状异常的模拟服务列表，Linux Chromium 回放时发现。

## 现象与影响

一个未选中服务的卡片状态无效导致目录空白。浏览器报告 Cannot read properties of undefined (reading 'includes')，其他服务无法打开。

## 复现步骤

构造含多个服务的目录，将未选中服务的 page.state 改为 invalid-state，选中服务另给一个错误格式的快照。进入目录并尝试切换到公共服务。

## 排查与根因

业务状态从响应映射到中文文案。未知枚举没有对应文案，直接调用字符串方法抛出异常。TypeScript 生成类型无法在运行时验证响应。

## 修复与回退

卡片查询状态前判断实际类型和字典自有属性。未知值显示页面异常，保留其他卡片的导航。若其他字段也出现无效响应，先核对 API 版本，停止展示受影响的内容并回退对应组件。

## 回归验证

tests/test_catalog.py::test_one_page_isolation 覆盖异常卡片和快照、缺失正文、单页拒绝和公共页导航。修复前 Chromium 报未捕获异常，修复后所有卡片可达。运行 python3 -m unittest discover -s tests -p test_catalog.py。

## 预防规则

对外部枚举提供文本降级。测试未选中的异常项，确认当前目录与其他服务继续可用。
