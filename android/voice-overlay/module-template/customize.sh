# The overlay goes into /product/overlay as a preinstalled static overlay.
set_perm_recursive "$MODPATH/system" 0 0 0755 0644 u:object_r:system_file:s0
