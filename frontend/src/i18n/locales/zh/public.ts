import sharedAdmin from 'virtual:onebridge-shared-labels/zh'
import mcp from './mcp'
import landing from './landing'
import common from './common'
import dashboard from './dashboard'
import channelMonitorV2 from './channelMonitorV2'
import batchImage from './batchImage'
import misc from './misc'

export default {
  mcp,
  ...landing,
  ...common,
  ...dashboard,
  ...channelMonitorV2,
  ...batchImage,
  admin: sharedAdmin,
  ...misc,
}
