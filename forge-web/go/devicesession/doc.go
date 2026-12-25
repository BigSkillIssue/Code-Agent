// Package devicesession is the device loop both workers run: it asks Forge Web for a session of an app,
// starts the app on this machine's device, hands the agent's actions to it and its answers back, until the
// session ends. What the device is (an Android emulator, a Windows Sandbox) is the worker's own business.
//
// Python had this twice, as device_client.py of each worker.
package devicesession
