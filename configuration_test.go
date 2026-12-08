package di

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type poolConfiguration struct {
	URL      string
	MaxConns int
}

type configuredPrototype struct {
	_             Scope `di.scope:"prototype"`
	configuration *poolConfiguration
}

func (p *configuredPrototype) Configure(configuration *poolConfiguration) error {
	p.configuration = configuration
	return nil
}

type configurationLookupBean struct {
	prototype *configuredPrototype
}

func (b *configurationLookupBean) Configure(*poolConfiguration) error {
	prototype, err := GetInstanceSafe("prototype")
	if err == nil {
		b.prototype = prototype.(*configuredPrototype)
	}
	return err
}

// Configure is a lifecycle callback, so it may look up beans whose own
// Configure has not run yet without deadlocking the container.
func TestConfigureCanLookUpConfiguredBeans(t *testing.T) {
	defer resetContainer()
	configuration := &poolConfiguration{URL: "postgres://db"}
	require.NoError(t, RegisterBeanConfiguration(configuration))
	_, err := RegisterBean("bean", reflect.TypeFor[*configurationLookupBean]())
	require.NoError(t, err)
	_, err = RegisterBean("prototype", reflect.TypeFor[*configuredPrototype]())
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() { done <- InitializeContainer() }()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("Configure deadlocked on a bean lookup")
	}
	require.Same(t, configuration, GetInstance("bean").(*configurationLookupBean).prototype.configuration)
}

// Close clears registrations for a fresh cycle, so the next cycle can register
// a configuration of the same type and its beans must receive the new value.
func TestCloseClearsConfigurations(t *testing.T) {
	defer resetContainer()
	for _, url := range []string{"postgres://first", "postgres://second"} {
		configuration := &poolConfiguration{URL: url}
		require.NoError(t, RegisterBeanConfiguration(configuration))
		_, err := RegisterBean("prototype", reflect.TypeFor[*configuredPrototype]())
		require.NoError(t, err)
		require.NoError(t, InitializeContainer())
		require.Same(t, configuration, GetInstance("prototype").(*configuredPrototype).configuration)
		Close()
	}
}

type configureWithoutResult struct{ called bool }

func (b *configureWithoutResult) Configure(*poolConfiguration) { b.called = true }

type configureWithOtherResult struct{ called bool }

func (b *configureWithOtherResult) Configure(*poolConfiguration) int { b.called = true; return 0 }

type configureVariadic struct{ called bool }

func (b *configureVariadic) Configure(...*poolConfiguration) error { b.called = true; return nil }

type configureWithTwoParameters struct{ called bool }

func (b *configureWithTwoParameters) Configure(*poolConfiguration, int) error {
	b.called = true
	return nil
}

// Only Configure methods with the func(T) error signature are configuration
// callbacks. Other methods named Configure are left alone instead of being
// called with the wrong arguments or having their results misread.
func TestConfigureMethodsOfOtherShapesAreNotCalled(t *testing.T) {
	for _, bean := range []any{
		&configureWithoutResult{},
		&configureWithOtherResult{},
		&configureVariadic{},
		&configureWithTwoParameters{},
	} {
		t.Run(reflect.TypeOf(bean).String(), func(t *testing.T) {
			defer resetContainer()
			require.NoError(t, RegisterBeanConfiguration(&poolConfiguration{}))
			require.NoError(t, RegisterBeanConfiguration([]*poolConfiguration{}))
			_, err := RegisterBeanInstance("bean", bean)
			require.NoError(t, err)
			require.NoError(t, InitializeContainer())
			require.False(t, reflect.ValueOf(bean).Elem().FieldByName("called").Bool())
		})
	}
}

type cacheConfiguration struct{ Size int }

type anyConfigurationBean struct{ configuration any }

func (b *anyConfigurationBean) Configure(configuration any) error {
	b.configuration = configuration
	return nil
}

// A Configure method whose parameter accepts several registered configurations
// must fail instead of receiving whichever one map iteration yields first.
func TestAmbiguousConfigurationFailsInitialization(t *testing.T) {
	defer resetContainer()
	require.NoError(t, RegisterBeanConfiguration(&poolConfiguration{}))
	require.NoError(t, RegisterBeanConfiguration(&cacheConfiguration{}))
	_, err := RegisterBean("bean", reflect.TypeFor[*anyConfigurationBean]())
	require.NoError(t, err)
	require.EqualError(t, InitializeContainer(), "more than one configuration found for bean: bean")
}

type configureCallRecorder struct {
	_      Scope `di.scope:"prototype"`
	called bool
}

func (b *configureCallRecorder) Configure(*poolConfiguration) error {
	b.called = true
	return nil
}

// Configure is found by name, so a bean may declare it for reasons unrelated to
// bean configuration. Without an assignable configuration, including one
// registered with a type that is not assignable to the parameter, Configure is
// skipped instead of failing startup.
func TestConfigureIsSkippedWithoutConfiguration(t *testing.T) {
	for name, configurations := range map[string][]any{
		"none":       nil,
		"other type": {&cacheConfiguration{}},
		"value type": {poolConfiguration{}},
	} {
		t.Run(name, func(t *testing.T) {
			defer resetContainer()
			for _, configuration := range configurations {
				require.NoError(t, RegisterBeanConfiguration(configuration))
			}
			_, err := RegisterBean("prototype", reflect.TypeFor[*configureCallRecorder]())
			require.NoError(t, err)
			require.NoError(t, InitializeContainer())
			instance, err := GetInstanceSafe("prototype")
			require.NoError(t, err)
			require.False(t, instance.(*configureCallRecorder).called)
		})
	}
}

type clientOptions struct{ timeout time.Duration }

type thirdPartyClient struct{ options *clientOptions }

func (c *thirdPartyClient) Configure(options *clientOptions) error {
	c.options = options
	return nil
}

type ptrConfBase struct{ configuration *poolConfiguration }

func (b *ptrConfBase) Configure(configuration *poolConfiguration) error {
	b.configuration = configuration
	return nil
}

type ptrConfBean struct{ *ptrConfBase }

// Beans of types that declare or promote an unrelated Configure method, such as
// supplied instances and factory results of types the application does not own,
// initialize as they did before bean configuration existed. A Configure method
// promoted through a nil embedded pointer is not called, so it cannot panic.
func TestUnrelatedConfigureMethodsDoNotFailStartup(t *testing.T) {
	for name, test := range map[string]struct {
		register func() error
		check    func(t *testing.T, bean any)
	}{
		"supplied instance": {
			func() error {
				_, err := RegisterBeanInstance("bean", &thirdPartyClient{options: &clientOptions{timeout: time.Second}})
				return err
			},
			func(t *testing.T, bean any) {
				require.Equal(t, time.Second, bean.(*thirdPartyClient).options.timeout)
			},
		},
		"factory result": {
			func() error {
				_, err := RegisterBeanFactory("bean", Singleton, func(context.Context) (any, error) {
					return &thirdPartyClient{}, nil
				})
				return err
			},
			func(t *testing.T, bean any) { require.Nil(t, bean.(*thirdPartyClient).options) },
		},
		"promoted through nil embedded pointer": {
			func() error { _, err := RegisterBean("bean", reflect.TypeFor[*ptrConfBean]()); return err },
			func(t *testing.T, bean any) { require.Nil(t, bean.(*ptrConfBean).ptrConfBase) },
		},
	} {
		for _, registerOther := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/other configuration registered=%t", name, registerOther), func(t *testing.T) {
				defer resetContainer()
				if registerOther {
					require.NoError(t, RegisterBeanConfiguration(&cacheConfiguration{}))
				}
				require.NoError(t, test.register())
				require.NoError(t, InitializeContainer())
				test.check(t, GetInstance("bean"))
			})
		}
	}
}

// A nil configuration would crash startup or reach Configure as nil, so it is
// rejected at registration.
func TestRegisterBeanConfigurationRejectsNil(t *testing.T) {
	defer resetContainer()
	require.EqualError(t, RegisterBeanConfiguration[any](nil), "bean configuration must not be nil")
	require.EqualError(t, RegisterBeanConfiguration((*poolConfiguration)(nil)), "bean configuration must not be nil")
	require.EqualError(t, RegisterBeanConfiguration(map[string]string(nil)), "bean configuration must not be nil")
	_, err := RegisterBean("bean", reflect.TypeFor[*anyConfigurationBean]())
	require.NoError(t, err)
	require.NoError(t, InitializeContainer())
	require.Nil(t, GetInstance("bean").(*anyConfigurationBean).configuration)
}

type configurationOrderDependency struct {
	events *[]string
}

func (d *configurationOrderDependency) Configure(configuration *configurationOrder) error {
	d.events = &configuration.events
	*d.events = append(*d.events, "dependency Configure")
	return nil
}

type configurationOrder struct{ events []string }

type configurationOrderBean struct {
	Dependency *configurationOrderDependency `di.inject:""`
	events     *[]string
}

func (b *configurationOrderBean) SetContext(context.Context) {
	b.record("SetContext")
}

func (b *configurationOrderBean) Configure(configuration *configurationOrder) error {
	b.events = &configuration.events
	b.record("Configure")
	return nil
}

func (b *configurationOrderBean) PostConstruct() error {
	b.record("PostConstruct")
	return nil
}

func (b *configurationOrderBean) record(event string) {
	if b.events != nil {
		*b.events = append(*b.events, event)
	}
}

// Configure runs after field injection, after the dependencies' own callbacks
// and SetContext, and before PostConstruct and postprocessors.
func TestConfigureCallbackOrder(t *testing.T) {
	defer resetContainer()
	configuration := &configurationOrder{}
	require.NoError(t, RegisterBeanConfiguration(configuration))
	_, err := RegisterBean("dependency", reflect.TypeFor[*configurationOrderDependency]())
	require.NoError(t, err)
	_, err = RegisterBean("bean", reflect.TypeFor[*configurationOrderBean]())
	require.NoError(t, err)
	require.NoError(t, RegisterBeanPostprocessor(reflect.TypeFor[*configurationOrderBean](), func(bean any) error {
		bean.(*configurationOrderBean).record("postprocessor")
		return nil
	}))
	require.NoError(t, InitializeContainer())
	require.NotNil(t, GetInstance("bean").(*configurationOrderBean).Dependency)
	// SetContext runs before Configure supplies the event log, so it is not recorded.
	require.Equal(t, []string{"dependency Configure", "Configure", "PostConstruct", "postprocessor"}, configuration.events)
}

type configuredBean struct {
	ctx           context.Context
	configuration *poolConfiguration
}

func (b *configuredBean) SetContext(ctx context.Context) { b.ctx = ctx }

func (b *configuredBean) configured() *poolConfiguration { return b.configuration }

func (b *configuredBean) Configure(configuration *poolConfiguration) error {
	if b.ctx == nil {
		return errors.New("Configure called before SetContext")
	}
	b.configuration = configuration
	return nil
}

type configuredSingleton struct {
	_ Scope `di.scope:"singleton"`
	configuredBean
}

type configuredRequest struct {
	_ Scope `di.scope:"request"`
	configuredBean
}

// Configuration is a lifecycle callback, so every registration form and scope
// receives it, including supplied instances and factory results, and a
// Configure method promoted from an embedded struct.
func TestConfigurationForEveryRegistrationAndScope(t *testing.T) {
	for name, test := range map[string]struct {
		register func() error
		resolve  func() any
	}{
		"singleton type": {
			func() error { _, err := RegisterBean("bean", reflect.TypeFor[*configuredSingleton]()); return err },
			func() any { return GetInstance("bean") },
		},
		"prototype type": {
			func() error { _, err := RegisterBean("bean", reflect.TypeFor[*configuredPrototypeBean]()); return err },
			func() any { return GetInstance("bean") },
		},
		"request type": {
			func() error { _, err := RegisterBean("bean", reflect.TypeFor[*configuredRequest]()); return err },
			func() any { return getRequestBeanInstance(context.Background(), "bean") },
		},
		"supplied instance": {
			func() error { _, err := RegisterBeanInstance("bean", &configuredBean{}); return err },
			func() any { return GetInstance("bean") },
		},
		"singleton factory": {
			func() error { return registerConfiguredFactory(Singleton) },
			func() any { return GetInstance("bean") },
		},
		"prototype factory": {
			func() error { return registerConfiguredFactory(Prototype) },
			func() any { return GetInstance("bean") },
		},
		"request factory": {
			func() error { return registerConfiguredFactory(Request) },
			func() any { return getRequestBeanInstance(context.Background(), "bean") },
		},
	} {
		t.Run(name, func(t *testing.T) {
			defer resetContainer()
			configuration := &poolConfiguration{URL: "postgres://db"}
			require.NoError(t, RegisterBeanConfiguration(configuration))
			require.NoError(t, test.register())
			require.NoError(t, InitializeContainer())
			bean := test.resolve().(interface{ configured() *poolConfiguration })
			require.Same(t, configuration, bean.configured())
		})
	}
}

type configuredPrototypeBean struct {
	_ Scope `di.scope:"prototype"`
	configuredBean
}

func registerConfiguredFactory(scope Scope) error {
	_, err := RegisterBeanFactory("bean", scope, func(context.Context) (any, error) {
		return &configuredBean{}, nil
	})
	return err
}

type configurationErrorBean struct {
	Dependency  *closableDependency `di.inject:""`
	initialized bool
}

func (b *configurationErrorBean) Configure(configuration *poolConfiguration) error {
	if configuration.URL == "" {
		return errors.New("invalid configuration")
	}
	return nil
}

func (b *configurationErrorBean) PostConstruct() error {
	b.initialized = true
	return nil
}

type closableDependency struct{ closed bool }

func (d *closableDependency) Close() error {
	d.closed = true
	return nil
}

// A Configure error fails startup before PostConstruct, rolls back the beans
// created by the attempt, and keeps registrations for a retry.
func TestConfigureErrorFailsInitialization(t *testing.T) {
	defer resetContainer()
	configuration := &poolConfiguration{}
	var dependencies []*closableDependency
	var beans []*configurationErrorBean
	require.NoError(t, RegisterBeanConfiguration(configuration))
	_, err := RegisterBean("dependency", reflect.TypeFor[*closableDependency]())
	require.NoError(t, err)
	require.NoError(t, RegisterBeanPostprocessor(reflect.TypeFor[*closableDependency](), func(bean any) error {
		dependencies = append(dependencies, bean.(*closableDependency))
		return nil
	}))
	_, err = RegisterBean("bean", reflect.TypeFor[*configurationErrorBean]())
	require.NoError(t, err)
	require.NoError(t, RegisterBeanPostprocessor(reflect.TypeFor[*configurationErrorBean](), func(bean any) error {
		beans = append(beans, bean.(*configurationErrorBean))
		return nil
	}))
	require.EqualError(t, InitializeContainer(), "invalid configuration")
	require.Empty(t, beans, "PostConstruct and postprocessors must not run after a Configure error")
	require.Len(t, dependencies, 1)
	require.True(t, dependencies[0].closed)

	configuration.URL = "postgres://db"
	require.NoError(t, InitializeContainer())
	bean := GetInstance("bean").(*configurationErrorBean)
	require.True(t, bean.initialized)
	require.Same(t, dependencies[1], bean.Dependency)
}

type panickingConfigurationBean struct{}

func (*panickingConfigurationBean) Configure(*poolConfiguration) error { panic("configure panic") }

// Like other lifecycle callbacks, a panicking Configure propagates the panic
// after startup has been rolled back.
func TestConfigurePanicPropagates(t *testing.T) {
	defer resetContainer()
	require.NoError(t, RegisterBeanConfiguration(&poolConfiguration{}))
	_, err := RegisterBean("bean", reflect.TypeFor[*panickingConfigurationBean]())
	require.NoError(t, err)
	require.PanicsWithValue(t, "configure panic", func() { _ = InitializeContainer() })
	_, err = GetInstanceSafe("bean")
	require.EqualError(t, err, "container is not initialized: can't lookup instances of beans yet")
}

type databaseConfiguration interface{ DSN() string }

type postgresConfiguration struct{ dsn string }

func (c postgresConfiguration) DSN() string { return c.dsn }

type interfaceConfiguredBean struct{ dsn string }

func (b *interfaceConfiguredBean) Configure(configuration databaseConfiguration) error {
	b.dsn = configuration.DSN()
	return nil
}

type valueConfiguredBean struct{ configuration poolConfiguration }

func (b *valueConfiguredBean) Configure(configuration poolConfiguration) error {
	b.configuration = configuration
	return nil
}

// A configuration is matched by assignability, so a Configure parameter can be
// an interface the configuration implements, or a struct value received by copy.
func TestConfigurationParameterTypes(t *testing.T) {
	defer resetContainer()
	require.NoError(t, RegisterBeanConfiguration(postgresConfiguration{dsn: "postgres://db"}))
	require.NoError(t, RegisterBeanConfiguration(poolConfiguration{MaxConns: 4}))
	_, err := RegisterBean("interface", reflect.TypeFor[*interfaceConfiguredBean]())
	require.NoError(t, err)
	_, err = RegisterBean("value", reflect.TypeFor[*valueConfiguredBean]())
	require.NoError(t, err)
	require.NoError(t, InitializeContainer())
	require.Equal(t, "postgres://db", GetInstance("interface").(*interfaceConfiguredBean).dsn)
	require.Equal(t, 4, GetInstance("value").(*valueConfiguredBean).configuration.MaxConns)
}

type ConfiguredRepositoryBase struct {
	configuration *poolConfiguration
}

func (b *ConfiguredRepositoryBase) Configure(configuration *poolConfiguration) error {
	b.configuration = configuration
	return nil
}

type CacheConfiguredBase struct{ configuration *cacheConfiguration }

func (b *CacheConfiguredBase) Configure(configuration *cacheConfiguration) error {
	b.configuration = configuration
	return nil
}

// Configure follows Go method promotion: one embedded Configure is promoted
// and called, while two at the same depth are ambiguous, so the bean has no
// Configure method and neither is called.
func TestPromotedConfigureMethods(t *testing.T) {
	defer resetContainer()
	type repository struct {
		ConfiguredRepositoryBase
		Dependency *embeddedDependency `di.inject:""`
	}
	type ambiguous struct {
		ConfiguredRepositoryBase
		CacheConfiguredBase
	}
	configuration := &poolConfiguration{}
	require.NoError(t, RegisterBeanConfiguration(configuration))
	require.NoError(t, RegisterBeanConfiguration(&cacheConfiguration{}))
	_, err := RegisterBean("dependency", reflect.TypeFor[*embeddedDependency]())
	require.NoError(t, err)
	_, err = RegisterBean("repository", reflect.TypeFor[*repository]())
	require.NoError(t, err)
	_, err = RegisterBean("ambiguous", reflect.TypeFor[*ambiguous]())
	require.NoError(t, err)
	require.NoError(t, InitializeContainer())
	repositoryBean := GetInstance("repository").(*repository)
	require.Same(t, configuration, repositoryBean.ConfiguredRepositoryBase.configuration)
	require.Same(t, GetInstance("dependency"), repositoryBean.Dependency)
	ambiguousBean := GetInstance("ambiguous").(*ambiguous)
	require.Nil(t, ambiguousBean.ConfiguredRepositoryBase.configuration)
	require.Nil(t, ambiguousBean.CacheConfiguredBase.configuration)
}

func TestRegisterBeanConfigurationTwice(t *testing.T) {
	defer resetContainer()
	first := &poolConfiguration{URL: "postgres://first"}
	require.NoError(t, RegisterBeanConfiguration(first))
	require.EqualError(t, RegisterBeanConfiguration(&poolConfiguration{URL: "postgres://second"}),
		"configuration of this type is already registered")
	_, err := RegisterBean("prototype", reflect.TypeFor[*configuredPrototype]())
	require.NoError(t, err)
	require.NoError(t, InitializeContainer())
	require.Same(t, first, GetInstance("prototype").(*configuredPrototype).configuration)
}

func TestRegisterBeanConfigurationAfterInitialization(t *testing.T) {
	defer resetContainer()
	require.NoError(t, InitializeContainer())
	require.EqualError(t, RegisterBeanConfiguration(&poolConfiguration{}),
		"container is already initialized: can't register bean configuration")
}

// Concurrent prototype resolutions configure their own instances.
func TestConcurrentConfiguration(t *testing.T) {
	defer resetContainer()
	configuration := &poolConfiguration{}
	require.NoError(t, RegisterBeanConfiguration(configuration))
	_, err := RegisterBean("prototype", reflect.TypeFor[*configuredPrototype]())
	require.NoError(t, err)
	require.NoError(t, InitializeContainer())
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			instance, err := GetInstanceSafe("prototype")
			if err == nil && instance.(*configuredPrototype).configuration != configuration {
				err = errors.New("prototype was not configured")
			}
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
}
