import common from './public'
import admin from './admin'
import tour from './admin/tour'
import adminAccessKeys from './adminAccessKeys'

export default {...common, onboarding: {...common.onboarding, admin: tour}, admin, adminAccessKeys}
