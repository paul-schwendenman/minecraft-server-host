package config

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"

	"github.com/paul/minecraftctl/pkg/envfile"
	"github.com/spf13/viper"
	"gopkg.in/yaml.v3"
)

const (
	DefaultWorldsDir = "/srv/minecraft-server"
	DefaultMapsDir   = "/srv/minecraft-server/maps"
	DefaultJarsDir   = "/opt/minecraft/jars"
	DefaultLockFile  = "/tmp/minecraft-map-build.lock"
	DefaultRconHost  = "127.0.0.1"
	DefaultRconPort  = 25575
)

// GlobalConfig holds the application-wide configuration
type GlobalConfig struct {
	WorldsDir string
	MapsDir   string
	JarsDir   string
	LockFile  string
	Rcon      RconConfig
}

// RconConfig holds RCON connection settings
type RconConfig struct {
	Host     string
	Port     int
	Password string
}

// MapConfig represents a per-world map-config.yml file
type MapConfig struct {
	Defaults MapDefaults     `yaml:"defaults" mapstructure:"defaults"`
	Maps     []MapDefinition `yaml:"maps" mapstructure:"maps"`
}

// MapDefaults holds default settings for all maps
type MapDefaults struct {
	Zoomout         int    `yaml:"zoomout" mapstructure:"zoomout"`
	Zoomin          int    `yaml:"zoomin" mapstructure:"zoomin"`
	ImageFormat     string `yaml:"imageformat" mapstructure:"imageformat"`
	ChunkProcessors int    `yaml:"chunkprocessors" mapstructure:"chunkprocessors"`
}

// MapDefinition defines a single map to render
type MapDefinition struct {
	Name         string     `yaml:"name" mapstructure:"name"`
	Dimension    string     `yaml:"dimension" mapstructure:"dimension"`
	OutputSubdir string     `yaml:"output_subdir" mapstructure:"output_subdir"`
	Zoomout      *int       `yaml:"zoomout,omitempty" mapstructure:"zoomout"`
	Zoomin       *int       `yaml:"zoomin,omitempty" mapstructure:"zoomin"`
	Options      MapOptions `yaml:"options,omitempty" mapstructure:"options"`
	// Crop limits the whole map (base render, ranges and preview) to a square
	// around a center: ranges are clipped to it. nil renders the whole dimension.
	Crop   *MapCrop   `yaml:"crop,omitempty" mapstructure:"crop"`
	Ranges []MapRange `yaml:"ranges,omitempty" mapstructure:"ranges"`
	// Schedule says which build trigger renders the map: periodic (the
	// default, also when empty), daily, or manual (only with --map or --force)
	Schedule string `yaml:"schedule,omitempty" mapstructure:"schedule"`
}

// Map build schedules
const (
	SchedulePeriodic = "periodic"
	ScheduleDaily    = "daily"
	ScheduleManual   = "manual"
)

// ValidSchedule reports whether s is a known map schedule ("" means periodic)
func ValidSchedule(s string) bool {
	switch s {
	case "", SchedulePeriodic, ScheduleDaily, ScheduleManual:
		return true
	}
	return false
}

// EffectiveSchedule returns the map's schedule, periodic when unset
func (m MapDefinition) EffectiveSchedule() string {
	if m.Schedule == "" {
		return SchedulePeriodic
	}
	return m.Schedule
}

// MapCrop is a square area, in blocks, that a map is limited to
type MapCrop struct {
	Center [2]int `yaml:"center" mapstructure:"center"`
	Radius int    `yaml:"radius" mapstructure:"radius"`
}

// MapOptions holds optional rendering options
type MapOptions struct {
	TopY    *int        `yaml:"topY,omitempty" mapstructure:"topY"`
	BottomY *int        `yaml:"bottomY,omitempty" mapstructure:"bottomY"`
	GndXray *bool       `yaml:"gndxray,omitempty" mapstructure:"gndxray"`
	Shadows interface{} `yaml:"shadows,omitempty" mapstructure:"shadows"` // can be bool or string
	Night   *bool       `yaml:"night,omitempty" mapstructure:"night"`
	Players *bool       `yaml:"players,omitempty" mapstructure:"players"`
}

// ShadowsToString normalizes a MapOptions.Shadows value (which YAML/mapstructure
// may decode as either a bool or a string, e.g. true or "3do") to its string form.
// Returns "" if v is nil or an unrecognized type.
func ShadowsToString(v interface{}) string {
	switch s := v.(type) {
	case string:
		return s
	case bool:
		if s {
			return "true"
		}
		return "false"
	default:
		return ""
	}
}

// MapRange defines a focused render area
type MapRange struct {
	Name    string `yaml:"name" mapstructure:"name"`
	Center  [2]int `yaml:"center" mapstructure:"center"`
	Radius  int    `yaml:"radius" mapstructure:"radius"`
	Zoomout *int   `yaml:"zoomout,omitempty" mapstructure:"zoomout"`
	Zoomin  *int   `yaml:"zoomin,omitempty" mapstructure:"zoomin"`
}

var globalConfig *GlobalConfig

// Init initializes the configuration system
func Init(cfgFile string) error {
	return InitWithEnvFile(cfgFile, "")
}

// InitWithEnvFile initializes the configuration system with an optional env file
func InitWithEnvFile(cfgFile, envFilePath string) error {
	// Host policy lives on the root disk, independent of the attached world's secrets.
	if policy, err := envfile.Load("/etc/minecraft-maps.env"); err == nil {
		policy.ExportIfNotSet()
	}
	// Auto-load minecraft.env to set RCON environment variables
	// This makes RCON commands work without manually exporting env vars
	if envFilePath == "" {
		envFilePath = envfile.DefaultMinecraftEnvPath
	}
	if ef, err := envfile.Load(envFilePath); err == nil {
		// Only export vars that aren't already set (env vars take precedence)
		ef.ExportIfNotSet()
	}
	// Ignore error if env file doesn't exist - it's optional

	// Set defaults
	viper.SetDefault("worlds_dir", DefaultWorldsDir)
	viper.SetDefault("maps_dir", DefaultMapsDir)
	viper.SetDefault("jars_dir", DefaultJarsDir)
	viper.SetDefault("lock_file", DefaultLockFile)
	viper.SetDefault("rcon.host", DefaultRconHost)
	viper.SetDefault("rcon.port", DefaultRconPort)

	// If config file is explicitly set, use it
	if cfgFile != "" {
		viper.SetConfigFile(cfgFile)
	} else {
		// Search in standard locations
		viper.SetConfigName("minecraftctl")
		viper.SetConfigType("yaml")
		viper.AddConfigPath("/etc")
		viper.AddConfigPath("$HOME/.config")
	}

	// Read config file (optional)
	if err := viper.ReadInConfig(); err != nil {
		// Config file not found is okay, we have defaults
		if _, ok := err.(viper.ConfigFileNotFoundError); !ok {
			return fmt.Errorf("error reading config file: %w", err)
		}
	}

	// Enable automatic environment variable reading
	viper.AutomaticEnv()

	// Set env prefix for MINECRAFT_ prefixed vars
	viper.SetEnvPrefix("MINECRAFT")

	// Bind environment variables - support both prefixed and non-prefixed variants
	// For nested keys like "rcon.password", Viper will look for MINECRAFT_RCON_PASSWORD
	// by default, but we also want to support RCON_PASSWORD directly
	viper.BindEnv("rcon.password", "RCON_PASSWORD")
	viper.BindEnv("rcon.host", "RCON_HOST")
	viper.BindEnv("rcon.port", "RCON_PORT")
	viper.BindEnv("worlds_dir", "WORLDS_DIR")
	viper.BindEnv("maps_dir", "MAPS_DIR")
	viper.BindEnv("jars_dir", "MINECRAFT_JARS_DIR")
	viper.BindEnv("lock_file", "LOCK_FILE")

	// Load global config
	globalConfig = &GlobalConfig{
		WorldsDir: viper.GetString("worlds_dir"),
		MapsDir:   viper.GetString("maps_dir"),
		JarsDir:   viper.GetString("jars_dir"),
		LockFile:  viper.GetString("lock_file"),
		Rcon: RconConfig{
			Host:     viper.GetString("rcon.host"),
			Port:     viper.GetInt("rcon.port"),
			Password: viper.GetString("rcon.password"),
		},
	}

	// Check environment variables directly (overrides Viper values)
	// This supports both RCON_PASSWORD and MINECRAFT_RCON_PASSWORD
	// Priority: RCON_PASSWORD > MINECRAFT_RCON_PASSWORD > config file > defaults
	if pwd := os.Getenv("RCON_PASSWORD"); pwd != "" {
		globalConfig.Rcon.Password = pwd
	} else if pwd := os.Getenv("MINECRAFT_RCON_PASSWORD"); pwd != "" {
		globalConfig.Rcon.Password = pwd
	}

	// Similar direct checks for other RCON settings
	if host := os.Getenv("RCON_HOST"); host != "" {
		globalConfig.Rcon.Host = host
	} else if host := os.Getenv("MINECRAFT_RCON_HOST"); host != "" {
		globalConfig.Rcon.Host = host
	}

	if portStr := os.Getenv("RCON_PORT"); portStr != "" {
		if port, err := strconv.Atoi(portStr); err == nil {
			globalConfig.Rcon.Port = port
		}
	} else if portStr := os.Getenv("MINECRAFT_RCON_PORT"); portStr != "" {
		if port, err := strconv.Atoi(portStr); err == nil {
			globalConfig.Rcon.Port = port
		}
	}

	// Expand environment variables in paths and password
	globalConfig.WorldsDir = expandEnv(globalConfig.WorldsDir)
	globalConfig.MapsDir = expandEnv(globalConfig.MapsDir)
	globalConfig.JarsDir = expandEnv(globalConfig.JarsDir)
	globalConfig.LockFile = expandEnv(globalConfig.LockFile)
	globalConfig.Rcon.Password = expandEnv(globalConfig.Rcon.Password)

	return nil
}

// Get returns the global configuration
// It always reads from Viper to ensure flags override config
func Get() *GlobalConfig {
	if globalConfig == nil {
		// Return defaults if not initialized
		return &GlobalConfig{
			WorldsDir: DefaultWorldsDir,
			MapsDir:   DefaultMapsDir,
			JarsDir:   DefaultJarsDir,
			LockFile:  DefaultLockFile,
			Rcon: RconConfig{
				Host: DefaultRconHost,
				Port: DefaultRconPort,
			},
		}
	}

	// Re-read from Viper to pick up any flags that were bound after Init()
	// This allows CLI flags to override the initial config
	cfg := &GlobalConfig{
		WorldsDir: viper.GetString("worlds_dir"),
		MapsDir:   viper.GetString("maps_dir"),
		JarsDir:   viper.GetString("jars_dir"),
		LockFile:  viper.GetString("lock_file"),
		Rcon: RconConfig{
			Host:     viper.GetString("rcon.host"),
			Port:     viper.GetInt("rcon.port"),
			Password: viper.GetString("rcon.password"),
		},
	}

	// Expand environment variables in paths and password
	cfg.WorldsDir = expandEnv(cfg.WorldsDir)
	cfg.MapsDir = expandEnv(cfg.MapsDir)
	cfg.JarsDir = expandEnv(cfg.JarsDir)
	cfg.LockFile = expandEnv(cfg.LockFile)
	cfg.Rcon.Password = expandEnv(cfg.Rcon.Password)

	return cfg
}

// LoadMapConfig loads a per-world map-config.yml file
func LoadMapConfig(worldPath string) (*MapConfig, error) {
	configPath := filepath.Join(worldPath, "map-config.yml")

	if _, err := os.Stat(configPath); os.IsNotExist(err) {
		return nil, fmt.Errorf("map-config.yml not found at %s", configPath)
	}

	v := viper.New()
	v.SetConfigFile(configPath)
	v.SetConfigType("yaml")

	if err := v.ReadInConfig(); err != nil {
		return nil, fmt.Errorf("failed to read map-config.yml: %w", err)
	}

	var mapConfig MapConfig
	if err := v.Unmarshal(&mapConfig); err != nil {
		return nil, fmt.Errorf("failed to unmarshal map-config.yml: %w", err)
	}

	// Set defaults if not specified. Zoom levels use IsSet rather than a zero
	// check because 0 is meaningful: zoomin: 0 renders no zoomed-in levels.
	if !v.IsSet("defaults.zoomout") {
		mapConfig.Defaults.Zoomout = 2
	}
	if !v.IsSet("defaults.zoomin") {
		mapConfig.Defaults.Zoomin = 1
	}
	// Not jpeg: uNmINeD 0.20.10-dev crashes encoding JPEG tiles, and its
	// lossless webp tiles come out smaller than JPEG anyway.
	if mapConfig.Defaults.ImageFormat == "" {
		mapConfig.Defaults.ImageFormat = "webp"
	}
	if mapConfig.Defaults.ChunkProcessors == 0 {
		mapConfig.Defaults.ChunkProcessors = 2
	}

	// Merge defaults with per-map settings
	for i := range mapConfig.Maps {
		if mapConfig.Maps[i].Zoomout == nil {
			zoomout := mapConfig.Defaults.Zoomout
			mapConfig.Maps[i].Zoomout = &zoomout
		}
		if mapConfig.Maps[i].Zoomin == nil {
			zoomin := mapConfig.Defaults.Zoomin
			mapConfig.Maps[i].Zoomin = &zoomin
		}
		if mapConfig.Maps[i].OutputSubdir == "" {
			mapConfig.Maps[i].OutputSubdir = mapConfig.Maps[i].Name
		}
	}

	return &mapConfig, nil
}

// SaveMapConfig saves a MapConfig to a YAML file
// If the path ends with ".yml" or ".yaml", it's treated as a full file path.
// Otherwise, it's treated as a directory and "map-config.yml" is appended.
func SaveMapConfig(path string, mapConfig *MapConfig) error {
	var configPath string
	baseName := strings.ToLower(filepath.Base(path))
	if strings.HasSuffix(baseName, ".yml") || strings.HasSuffix(baseName, ".yaml") {
		// Path is already a full file path
		configPath = path
	} else {
		// Path is a directory, append map-config.yml
		configPath = filepath.Join(path, "map-config.yml")
	}

	// Create parent directory if needed
	dir := filepath.Dir(configPath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("failed to create directory: %w", err)
	}

	// Marshal to YAML
	data, err := yaml.Marshal(mapConfig)
	if err != nil {
		return fmt.Errorf("failed to marshal map-config.yml: %w", err)
	}

	// Write file
	if err := os.WriteFile(configPath, data, 0644); err != nil {
		return fmt.Errorf("failed to write map-config.yml: %w", err)
	}

	return nil
}

// fieldByPathName finds the struct field a dot-path segment names. It matches
// the field's yaml key first (so paths read like map-config.yml, e.g.
// "imageformat", "output_subdir", "topY"), then the Go field name ignoring case.
func fieldByPathName(current reflect.Value, name string) reflect.Value {
	t := current.Type()
	for i := 0; i < t.NumField(); i++ {
		key := strings.Split(t.Field(i).Tag.Get("yaml"), ",")[0]
		if key == name {
			return current.Field(i)
		}
	}
	for i := 0; i < t.NumField(); i++ {
		if strings.EqualFold(t.Field(i).Name, name) {
			return current.Field(i)
		}
	}
	return reflect.Value{}
}

// resolvePathSegment navigates from current to the field (or slice element,
// for a segment like "maps[0]") named by one dot-path segment, following a
// trailing pointer. pathSoFar is the joined path up to and including this
// segment, used only for error messages.
func resolvePathSegment(current reflect.Value, part string, pathSoFar string) (reflect.Value, error) {
	fieldName := part
	index := -1
	if idx := strings.Index(part, "["); idx != -1 {
		fieldName = part[:idx]
		re := regexp.MustCompile(`\[(\d+)\]`)
		matches := re.FindStringSubmatch(part)
		if len(matches) < 2 {
			return reflect.Value{}, fmt.Errorf("invalid array index in path: %s", part)
		}
		parsedIndex, err := strconv.Atoi(matches[1])
		if err != nil {
			return reflect.Value{}, fmt.Errorf("invalid array index: %w", err)
		}
		index = parsedIndex
	}

	field := fieldByPathName(current, fieldName)
	if !field.IsValid() {
		return reflect.Value{}, fmt.Errorf("field not found: %s", fieldName)
	}

	next := field
	if index >= 0 {
		if field.Kind() != reflect.Slice {
			return reflect.Value{}, fmt.Errorf("field is not a slice: %s", fieldName)
		}
		if index >= field.Len() {
			return reflect.Value{}, fmt.Errorf("array index out of range: %d (length: %d)", index, field.Len())
		}
		next = field.Index(index)
	}

	if next.Kind() == reflect.Ptr {
		if next.IsNil() {
			return reflect.Value{}, fmt.Errorf("field is nil: %s", pathSoFar)
		}
		next = next.Elem()
	}

	return next, nil
}

// GetConfigField retrieves a field value from MapConfig using dot notation path
// Examples: "defaults.zoomout", "maps[0].name", "maps[0].options.shadows"
func GetConfigField(path string, mapConfig *MapConfig) (interface{}, error) {
	if mapConfig == nil {
		return nil, fmt.Errorf("mapConfig cannot be nil")
	}
	if path == "" {
		return mapConfig, nil
	}

	parts := strings.Split(path, ".")
	current := reflect.ValueOf(mapConfig).Elem()

	for i, part := range parts {
		next, err := resolvePathSegment(current, part, strings.Join(parts[:i+1], "."))
		if err != nil {
			return nil, err
		}
		current = next
	}

	return current.Interface(), nil
}

// SetConfigField sets a field value in MapConfig using dot notation path
// Examples: "defaults.zoomout", "maps[0].options.shadows", "maps[0].ranges[0].radius"
func SetConfigField(path string, value interface{}, mapConfig *MapConfig) error {
	if mapConfig == nil {
		return fmt.Errorf("mapConfig cannot be nil")
	}
	if path == "" {
		return fmt.Errorf("path cannot be empty")
	}

	parts := strings.Split(path, ".")
	current := reflect.ValueOf(mapConfig).Elem()

	// Navigate through every segment except the last, exactly as GetConfigField does.
	for i := 0; i < len(parts)-1; i++ {
		next, err := resolvePathSegment(current, parts[i], strings.Join(parts[:i+1], "."))
		if err != nil {
			return err
		}
		current = next
	}

	lastPart := parts[len(parts)-1]

	// A final segment with an index (e.g. "maps[0]") targets a whole array
	// element rather than a scalar field; we don't support setting those.
	if strings.Contains(lastPart, "[") {
		if _, err := resolvePathSegment(current, lastPart, path); err != nil {
			return err
		}
		return fmt.Errorf("setting entire array elements is not supported")
	}

	field := fieldByPathName(current, lastPart)
	if !field.IsValid() {
		return fmt.Errorf("field not found: %s", lastPart)
	}
	if !field.CanSet() {
		return fmt.Errorf("field cannot be set: %s", lastPart)
	}

	val := reflect.ValueOf(value)
	// Convert value to appropriate type
	if field.Kind() != val.Kind() {
		// Try to convert
		if val.CanConvert(field.Type()) {
			val = val.Convert(field.Type())
		} else {
			return fmt.Errorf("cannot convert value type %v to field type %v", val.Type(), field.Type())
		}
	}

	// Handle pointer fields
	if field.Kind() == reflect.Ptr {
		// Create a new pointer of the correct type
		ptr := reflect.New(field.Type().Elem())
		if val.CanConvert(field.Type().Elem()) {
			ptr.Elem().Set(val.Convert(field.Type().Elem()))
		} else {
			return fmt.Errorf("cannot convert value type %v to pointer element type %v", val.Type(), field.Type().Elem())
		}
		field.Set(ptr)
	} else {
		field.Set(val)
	}

	return nil
}

// ValidateMapConfig validates a MapConfig and returns a list of error messages
func ValidateMapConfig(mapConfig *MapConfig) []string {
	var errs []string

	// Validate defaults
	if mapConfig.Defaults.Zoomout < 0 {
		errs = append(errs, "defaults.zoomout must be >= 0")
	}
	if mapConfig.Defaults.Zoomin < 0 {
		errs = append(errs, "defaults.zoomin must be >= 0")
	}
	if mapConfig.Defaults.ImageFormat != "" {
		validFormats := map[string]bool{"jpeg": true, "png": true, "webp": true}
		if !validFormats[strings.ToLower(mapConfig.Defaults.ImageFormat)] {
			errs = append(errs, fmt.Sprintf("defaults.imageformat must be one of: jpeg, png, webp (got: %s)", mapConfig.Defaults.ImageFormat))
		}
	}
	if mapConfig.Defaults.ChunkProcessors < 1 {
		errs = append(errs, "defaults.chunkprocessors must be >= 1")
	}

	// Validate maps
	if len(mapConfig.Maps) == 0 {
		errs = append(errs, "at least one map definition is required")
	}

	validDimensions := map[string]bool{"overworld": true, "nether": true, "end": true}
	validShadowValues := map[string]bool{"true": true, "false": true, "2d": true, "3d": true, "3do": true}

	for i, m := range mapConfig.Maps {
		if m.Name == "" {
			errs = append(errs, fmt.Sprintf("maps[%d].name is required", i))
		}
		if m.Dimension == "" {
			errs = append(errs, fmt.Sprintf("maps[%d].dimension is required", i))
		} else if !validDimensions[m.Dimension] {
			errs = append(errs, fmt.Sprintf("maps[%d].dimension must be one of: overworld, nether, end (got: %s)", i, m.Dimension))
		}

		// Validate shadow value if set
		if m.Options.Shadows != nil {
			shadowStr := ShadowsToString(m.Options.Shadows)
			if shadowStr != "" && !validShadowValues[strings.ToLower(shadowStr)] {
				errs = append(errs, fmt.Sprintf("maps[%d].options.shadows must be one of: true, false, 2d, 3d, 3do (got: %v)", i, m.Options.Shadows))
			}
		}

		// Validate zoom levels
		if m.Zoomout != nil && *m.Zoomout < 0 {
			errs = append(errs, fmt.Sprintf("maps[%d].zoomout must be >= 0", i))
		}
		if m.Zoomin != nil && *m.Zoomin < 0 {
			errs = append(errs, fmt.Sprintf("maps[%d].zoomin must be >= 0", i))
		}

		if !ValidSchedule(m.Schedule) {
			errs = append(errs, fmt.Sprintf("maps[%d] (%s): schedule must be one of: periodic, daily, manual (got: %s)", i, m.Name, m.Schedule))
		}

		if m.Crop != nil && m.Crop.Radius <= 0 {
			errs = append(errs, fmt.Sprintf("maps[%d].crop.radius must be > 0", i))
		}

		// Validate ranges
		for j, r := range m.Ranges {
			if r.Name == "" {
				errs = append(errs, fmt.Sprintf("maps[%d].ranges[%d].name is required", i, j))
			}
			if r.Radius <= 0 {
				errs = append(errs, fmt.Sprintf("maps[%d].ranges[%d].radius must be > 0", i, j))
			}
			if r.Zoomout != nil && *r.Zoomout < 0 {
				errs = append(errs, fmt.Sprintf("maps[%d].ranges[%d].zoomout must be >= 0", i, j))
			}
			if r.Zoomin != nil && *r.Zoomin < 0 {
				errs = append(errs, fmt.Sprintf("maps[%d].ranges[%d].zoomin must be >= 0", i, j))
			}
		}
	}

	return errs
}

// expandEnv expands environment variables in a string
func expandEnv(s string) string {
	return os.ExpandEnv(s)
}
